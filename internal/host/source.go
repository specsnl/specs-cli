package host

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// nameRe matches a GitHub owner or repo name: starts and ends with alphanumeric,
// middle may include dots, underscores, hyphens. Single-char names are allowed.
var nameRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$`)

const (
	maxOwnerLen = 39
	maxRepoLen  = 100
)

// Source represents a resolved template source — either a remote clone target or a local path.
type Source struct {
	CloneURL  string // empty for local paths
	LocalPath string // empty for remote sources
	Branch    string // empty = default branch (HEAD)
}

// IsLocal reports whether the source is a local path rather than a remote URL.
func (s *Source) IsLocal() bool {
	return s.LocalPath != ""
}

// IsSSH reports whether the source uses SSH transport.
func (s *Source) IsSSH() bool {
	return strings.HasPrefix(s.CloneURL, "ssh://") ||
		(strings.Contains(s.CloneURL, "@") && strings.Contains(s.CloneURL, ":"))
}

// PublicName returns a name for a remote source that is safe to write into a generated
// project: owner/repo for GitHub, otherwise the clone URL without credentials. It is
// empty for a local source, so that a path is never exposed.
//
// An SSH URL keeps its user name, which is part of the address, but not a password.
func (s *Source) PublicName() string {
	if s.IsLocal() {
		return ""
	}

	if isScpStyle(s.CloneURL) {
		address, path, _ := strings.Cut(s.CloneURL, ":")
		_, hostname, _ := strings.Cut(address, "@")

		if name, ok := gitHubName(hostname, path); ok {
			return name
		}

		return trimRepoSuffix(s.CloneURL)
	}

	u, err := url.Parse(s.CloneURL)
	if err != nil {
		return ""
	}

	if name, ok := gitHubName(u.Hostname(), u.Path); ok {
		return name
	}

	if u.Scheme == "ssh" && u.User != nil {
		u.User = url.User(u.User.Username())
	} else {
		u.User = nil
	}

	// A query can carry an access token.
	u.RawQuery, u.ForceQuery = "", false
	u.Fragment, u.RawFragment = "", ""

	return trimRepoSuffix(u.String())
}

// gitHubName returns owner/repo when hostname and path name a repository on GitHub.
func gitHubName(hostname, path string) (string, bool) {
	name := trimRepoSuffix(strings.TrimPrefix(path, "/"))

	if !strings.EqualFold(hostname, "github.com") || strings.Count(name, "/") != 1 {
		return "", false
	}

	return name, true
}

func trimRepoSuffix(s string) string {
	return strings.TrimSuffix(strings.TrimRight(s, "/"), ".git")
}

// Parse parses a source string into a Source.
//
// GitHub is the default host, so a bare owner/repo needs no prefix. Any other
// host is named in full.
//
// Accepted formats:
//   - user/repo                     GitHub shorthand
//   - user/repo:branch              GitHub shorthand with branch
//   - github:user/repo              Deprecated alias for the above
//   - https://github.com/user/repo  Full HTTPS URL (optional .git suffix is stripped)
//   - git@github.com:user/repo      SCP-style SSH URL (optional .git suffix is stripped)
//   - ssh://git@github.com/user/repo Explicit SSH URL
//   - file:./path                   Explicit local-path prefix
//   - ./path  ../path  /path        Implicit local path (relative or absolute)
//
// The shorthand is tried last, so every other form wins first and only a string
// that is nothing else is read as owner/repo. One consequence: a relative path
// must be written with a leading ./ — a bare "templates/go" is a repository, not
// a directory.
func Parse(input string) (*Source, error) {
	switch {
	case strings.HasPrefix(input, "github:"):
		// Deprecated: GitHub is the default host, so the prefix is redundant.
		// Still accepted so existing scripts and saved commands keep working.
		return parseGitHub(strings.TrimPrefix(input, "github:"), input)
	case strings.HasPrefix(input, "https://") || strings.HasPrefix(input, "http://"):
		return parseHTTPS(input)
	case strings.HasPrefix(input, "ssh://"):
		return parseSSH(input)
	case isScpStyle(input):
		return parseSSH(input)
	case strings.HasPrefix(input, "file:"):
		return &Source{LocalPath: strings.TrimPrefix(input, "file:")}, nil
	case strings.HasPrefix(input, "./") || strings.HasPrefix(input, "../") || strings.HasPrefix(input, "/"):
		return &Source{LocalPath: input}, nil
	default:
		// A scheme that reached here is one we do not support, and is plainly
		// not a shorthand. Saying so beats letting the shorthand parser report
		// a missing owner/repo separator in a string full of slashes.
		if strings.Contains(input, "://") {
			return nil, fmt.Errorf("unsupported scheme in source %q — use https://, http:// or ssh://", input)
		}

		// Anything left is either a shorthand or a typo. Frame the shorthand's
		// own error with the accepted forms, so the reader learns what was
		// expected and not only which rule the input broke.
		src, err := parseGitHub(input, input)
		if err != nil {
			return nil, fmt.Errorf(
				"unrecognised source %q — expected owner/repo, an HTTPS or SSH URL, or a local path (./x, ../x, /x): %w",
				input, err)
		}

		return src, nil
	}
}

// parseGitHub handles the owner/repo and owner/repo:branch shorthands. rest is
// the source with any github: prefix already stripped; input is the string the
// user typed, used in error messages.
func parseGitHub(rest, input string) (*Source, error) {
	parts := strings.SplitN(rest, ":", 2)

	repoPart := parts[0]

	before, after, ok := strings.Cut(repoPart, "/")
	if !ok {
		return nil, fmt.Errorf("invalid github source: missing owner/repo separator in %q", input)
	}

	owner := before
	repo := after

	if strings.Contains(repo, "/") {
		return nil, fmt.Errorf("invalid github source: too many path segments in %q", input)
	}

	if err := validateGitHubName("owner", owner, maxOwnerLen); err != nil {
		return nil, fmt.Errorf("invalid github source: %w", err)
	}

	if err := validateGitHubName("repo", repo, maxRepoLen); err != nil {
		return nil, fmt.Errorf("invalid github source: %w", err)
	}

	s := &Source{
		CloneURL: "https://github.com/" + owner + "/" + repo,
	}

	if len(parts) == 2 {
		branch := parts[1]
		if err := validateBranch(branch); err != nil {
			return nil, fmt.Errorf("invalid github source: %w", err)
		}

		s.Branch = branch
	}

	return s, nil
}

func validateGitHubName(kind, name string, maxLen int) error {
	if name == "" {
		return fmt.Errorf("%s is empty", kind)
	}

	if len(name) > maxLen {
		return fmt.Errorf("%s %q exceeds %d characters", kind, name, maxLen)
	}

	if !nameRe.MatchString(name) {
		return fmt.Errorf("%s name %q is not a valid GitHub name (use letters, numbers, dots, hyphens, underscores)", kind, name)
	}

	return nil
}

// validateBranch checks that a branch name is non-empty, has no whitespace, and no "..".
func validateBranch(branch string) error {
	if branch == "" {
		return fmt.Errorf("branch is empty")
	}

	if strings.ContainsAny(branch, " \t\n\r") {
		return fmt.Errorf("branch %q contains whitespace", branch)
	}

	if strings.Contains(branch, "..") {
		return fmt.Errorf("branch %q contains \"..\"", branch)
	}

	return nil
}

// parseHTTPS normalises a full HTTPS URL: strips a trailing ".git" suffix.
func parseHTTPS(input string) (*Source, error) {
	u, err := url.Parse(input)
	if err != nil {
		return nil, fmt.Errorf("invalid HTTPS URL %q: %w", input, err)
	}

	if u.Host == "" {
		return nil, fmt.Errorf("invalid HTTPS URL %q: missing host", input)
	}

	if err := validateURLPath(u.Path, input); err != nil {
		return nil, err
	}

	return &Source{CloneURL: strings.TrimSuffix(input, ".git")}, nil
}

// parseSSH stores an SSH URL as-is, stripping a trailing ".git" suffix.
func parseSSH(input string) (*Source, error) {
	if strings.HasPrefix(input, "ssh://") {
		u, err := url.Parse(input)
		if err != nil {
			return nil, fmt.Errorf("invalid SSH URL %q: %w", input, err)
		}

		if u.Host == "" {
			return nil, fmt.Errorf("invalid SSH URL %q: missing host", input)
		}

		if err := validateURLPath(u.Path, input); err != nil {
			return nil, err
		}
	} else {
		// SCP-style: user@host:path
		colonIdx := strings.Index(input, ":")

		path := input[colonIdx+1:]
		if err := validateScpPath(path, input); err != nil {
			return nil, err
		}
	}

	return &Source{CloneURL: strings.TrimSuffix(input, ".git")}, nil
}

// validateURLPath checks that a URL path has at least two non-empty segments (owner and repo).
func validateURLPath(path, input string) error {
	p := strings.TrimPrefix(path, "/")
	p = strings.TrimSuffix(p, ".git")

	if countNonEmptySegments(p) < 2 {
		return fmt.Errorf("invalid URL %q: path must have at least two non-empty segments (owner/repo)", input)
	}

	return nil
}

// validateScpPath checks that an SCP-style path (no leading slash) has at least two non-empty segments.
func validateScpPath(path, input string) error {
	p := strings.TrimSuffix(path, ".git")
	if countNonEmptySegments(p) < 2 {
		return fmt.Errorf("invalid SSH URL %q: path must have at least two non-empty segments (owner/repo)", input)
	}

	return nil
}

func countNonEmptySegments(path string) int {
	n := 0

	for seg := range strings.SplitSeq(path, "/") {
		if seg != "" {
			n++
		}
	}

	return n
}

// isScpStyle detects SCP-style SSH URLs (git@host:path) — has "@" before ":" and no "://" scheme.
func isScpStyle(input string) bool {
	atIdx := strings.Index(input, "@")
	colonIdx := strings.Index(input, ":")

	return atIdx > 0 && colonIdx > atIdx && !strings.Contains(input, "://")
}
