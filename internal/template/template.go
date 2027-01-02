package template

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	texttemplate "text/template"
	"unicode/utf8"

	"github.com/Masterminds/semver/v3"

	"github.com/specsnl/specs-cli/internal/specs"
	"github.com/specsnl/specs-cli/internal/util/osutil"
)

// Config holds options that control template loading and execution behaviour.
type Config struct {
	// SafeMode disables the env and filesystem sprout registries and must be
	// combined with skipping hooks at the command layer. Use this when executing
	// templates from untrusted sources.
	SafeMode bool

	// Delims overrides the default [[ ]] template delimiters. The zero value
	// resolves to specs.DefaultDelimiters. Set this field to support per-project
	// custom delimiters read from project.yaml.
	Delims specs.Delimiters

	// ContinueOnRenderError switches from the default fail-fast behaviour to the
	// legacy warn-and-copy mode: parse or execution errors are recorded as
	// RenderWarnings and the file is copied verbatim instead of aborting Execute.
	// Enable this via --continue-on-error when the template has intentionally
	// unrenderable files that cannot use .specsverbatim.
	ContinueOnRenderError bool

	// RejectEscapingPaths makes a rendered path outside the output directory
	// abort Execute instead of being skipped with a warning. Set it for cloned
	// templates: their file names, and the defaults they render with, were
	// written by someone else.
	RejectEscapingPaths bool

	// Version is the running specs CLI version, injected by the cmd layer so that
	// Get() can enforce a template's __specs__version constraint without pkg/template
	// importing pkg/cmd. An empty value or "dev" (or any otherwise unparseable
	// version) skips the constraint check.
	Version string
}

// delims returns the configured delimiters, falling back to specs.DefaultDelimiters
// when the zero value was left unset.
func (c Config) delims() specs.Delimiters {
	if c.Delims.Left == "" {
		return specs.DefaultDelimiters
	}

	return c.Delims
}

// ignoredFiles are always skipped — they are OS/editor metadata, not template content.
var ignoredFiles = map[string]bool{
	".DS_Store": true,
	"Thumbs.db": true,
}

// RenderWarning records a non-fatal issue encountered while rendering a template file.
// A file whose content failed to render is still written as a verbatim copy; a file
// or directory whose name failed to render is not written at all (Skipped).
// Only produced when Config.ContinueOnRenderError is true.
type RenderWarning struct {
	Path    string // template-relative path of the affected file
	Err     error
	Preview string // first ~80 bytes of the unrendered source content; helps grep for stragglers
	Skipped bool   // the name failed to render, so the path (and a directory's subtree) was not written
}

// PathError records a file or directory whose rendered path is outside the
// output directory.
type PathError struct {
	Path     string // template-relative source path, e.g. template/{{ .Dir }}/x.txt
	Rendered string
}

func (e *PathError) Error() string {
	return fmt.Sprintf("%s → %s: %v", e.Path, e.Rendered, specs.ErrPathOutside)
}

func (e *PathError) Unwrap() error { return specs.ErrPathOutside }

// Template holds everything needed to execute a boilr template.
type Template struct {
	Root         string              // path to the template root (contains project.yaml + template/)
	Context      map[string]any      // user input map with referenced defaults resolved
	Defaults     *ReferencedDefaults // referenced defaults as written; render them again via Resolve once the values they reference are final
	ComputedDefs map[string]string   // raw computed definitions; caller must apply via ApplyComputed before Execute
	Conditionals Conditionals        // varName → Cond; absent means always prompt
	Referenced   map[string]bool     // schema variables referenced in template files or computed expressions
	Reserved     map[string]any      // recognised reserved config values (e.g. __delimiters), exposed to templates during rendering
	Metadata     *Metadata           // nil if __metadata.json is absent
	Origin       Origin              // exposed to templates as __template; set by the caller
	Warnings     []RenderWarning     // non-fatal render issues collected during Execute
	LinkWarnings []*osutil.LinkError // symlinks Execute skipped or removed from the output
	PathWarnings []*PathError        // files and directories Execute skipped because their rendered path escapes
	variables    []string            // names of the project file's variables, exposed to templates as __values
	cfg          Config
	funcMap      texttemplate.FuncMap
	verbatim     *VerbatimRules
}

// FuncMap returns the template's function map. Used by callers that need to pass
// the same FuncMap to hooks or ApplyComputed.
func (t *Template) FuncMap() texttemplate.FuncMap {
	return t.funcMap
}

// Delims returns the delimiter pair in use for this template. Callers such as
// hooks.Run need this to render [[ ]]-style expressions with the same delimiters.
func (t *Template) Delims() specs.Delimiters {
	return t.cfg.delims()
}

// Get loads a template from templateRoot. The root must contain either project.yaml or
// project.json, and a template/ subdirectory.
func Get(templateRoot string, cfg Config) (*Template, error) {
	slog.Debug("loading template", "template", templateRoot)

	funcMap := FuncMap(cfg)

	// Resolve delimiters: __delimiters in project.yaml > cfg.Delims > DefaultDelimiters.
	// Write the resolved value back into cfg so methods on the returned Template
	// (renderName, renderFile, Delims, …) all see the same delimiters.
	delims, err := ExtractProjectDelimiters(templateRoot, cfg.delims())
	if err != nil {
		return nil, fmt.Errorf("reading delimiters from project file: %w", err)
	}

	cfg.Delims = delims

	// Enforce a template-declared __specs__version constraint against the running CLI.
	// Fires for both `specs use` and `specs template use`; `template save` never calls Get().
	if err := checkSpecsVersion(templateRoot, cfg.Version); err != nil {
		return nil, err
	}

	userCtx, defaults, computedDefs, err := LoadUserContext(templateRoot, funcMap, delims)
	if err != nil {
		return nil, err
	}

	// Reserved config keys are stripped from userCtx but their values are still made
	// available to templates under their original key (e.g. {{ .__specs__version }}).
	reserved, err := ReservedValues(templateRoot)
	if err != nil {
		return nil, err
	}

	conds, referenced, err := AnalyzeConditionals(templateRoot, userCtx, funcMap, delims)
	if err != nil {
		return nil, err
	}

	// Also count variables that only appear in computed expressions as referenced.
	for _, expr := range computedDefs {
		for _, key := range extractRefs(expr, funcMap, delims) {
			if _, inSchema := userCtx[key]; inSchema {
				referenced[key] = true
			}
		}
	}

	verbatim, err := LoadVerbatim(templateRoot)
	if err != nil {
		return nil, err
	}

	meta, err := LoadMetadata(templateRoot) // missing metadata is not an error
	if err != nil {
		slog.Debug("failed to parse template metadata", "template", templateRoot, "error", err)
	}

	slog.Debug("template loaded", "template", templateRoot, "keys", len(userCtx), "computed", len(computedDefs))

	return &Template{
		Root:         templateRoot,
		Context:      userCtx,
		Defaults:     defaults,
		ComputedDefs: computedDefs,
		Conditionals: conds,
		Referenced:   referenced,
		Reserved:     reserved,
		Metadata:     meta,
		variables:    slices.Collect(maps.Keys(userCtx)),
		cfg:          cfg,
		funcMap:      funcMap,
		verbatim:     verbatim,
	}, nil
}

// checkSpecsVersion enforces a __specs__version constraint declared in project.yaml
// against the running CLI version. It is a no-op when the key is absent.
//
// When cliVersion is empty, "dev", or otherwise unparseable, the check is skipped and
// a debug log is emitted: developers building from source (Version defaults to "dev")
// must never be locked out. This mirrors how latestSemverTag tolerates unparseable tags.
func checkSpecsVersion(templateRoot, cliVersion string) error {
	constraint, raw, err := ExtractSpecsVersion(templateRoot)
	if err != nil {
		return err
	}

	if constraint == nil {
		return nil // no constraint declared — nothing to enforce
	}

	v, err := semver.NewVersion(cliVersion)
	if err != nil {
		slog.Debug("skipping specs version check: CLI version is not a parseable semver",
			"version", cliVersion, "constraint", raw)

		return nil
	}

	if !constraint.Check(v) {
		return fmt.Errorf("%w: template requires specs %s, but this binary is %s",
			specs.ErrSpecsVersionUnsatisfied, raw, cliVersion)
	}

	return nil
}

// renderContext returns Context plus the reserved names templates can read: the
// recognised config values, __values and __template. They are kept out of Context so
// they are never prompted for or flagged as unused, and cannot collide with a user or
// computed value: CheckReservedNames forbids those names.
func (t *Template) renderContext() map[string]any {
	values := make(map[string]any, len(t.variables))

	for _, k := range t.variables {
		if v, ok := t.Context[k]; ok {
			values[k] = v
		}
	}

	ctx := make(map[string]any, len(t.Context)+len(t.Reserved)+2)
	maps.Copy(ctx, t.Context)
	maps.Copy(ctx, t.Reserved)
	ctx[specs.TemplateValuesKey] = values
	ctx[specs.TemplateOriginKey] = t.Origin.values()

	return ctx
}

// Execute renders the template/ subdirectory into targetDir, which must already exist.
// Context must already contain all resolved values (user inputs and computed); call
// ApplyComputed before Execute when ComputedDefs are present.
func (t *Template) Execute(targetDir string) error {
	ctx := t.renderContext()
	srcRoot := filepath.Join(t.Root, specs.TemplateDirFile)

	slog.Debug("starting template execution", "template", t.Root, "dest", targetDir)

	var rendered, skipped, verbatim int

	var links []outputLink

	walkErr := filepath.WalkDir(srcRoot, func(srcPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		rel, _ := filepath.Rel(srcRoot, srcPath)
		if rel == "." {
			return nil // skip the root itself
		}

		if ignoredFiles[d.Name()] {
			if d.IsDir() {
				return filepath.SkipDir
			}

			return nil
		}

		segments, err := t.renderPath(rel, ctx)
		if err != nil {
			if !t.cfg.ContinueOnRenderError {
				return fmt.Errorf("rendering name %s: %w", path.Join(specs.TemplateDirFile, filepath.ToSlash(rel)), err)
			}

			slog.Debug("file decision", "path", rel, "action", "skip name error", "error", err)

			t.Warnings = append(t.Warnings, RenderWarning{Path: filepath.ToSlash(rel), Err: err, Skipped: true})

			if d.IsDir() {
				return filepath.SkipDir
			}

			skipped++

			return nil
		}

		// A segment that renders empty is a conditional that rendered its name
		// away, which excludes the whole subtree.
		if slices.ContainsFunc(segments, isBlank) {
			slog.Debug("skipping path", "path", rel)

			if d.IsDir() {
				return filepath.SkipDir
			}

			skipped++

			return nil
		}

		destRel := strings.Join(segments, string(filepath.Separator))

		if !filepath.IsLocal(destRel) {
			slog.Debug("file decision", "path", rel, "rendered", destRel, "action", "skip outside")

			t.PathWarnings = append(t.PathWarnings, &PathError{
				Path:     path.Join(specs.TemplateDirFile, filepath.ToSlash(rel)),
				Rendered: destRel,
			})

			if d.IsDir() {
				return filepath.SkipDir
			}

			skipped++

			return nil
		}

		destPath := filepath.Join(targetDir, destRel)

		if d.IsDir() {
			return os.MkdirAll(destPath, 0755)
		}

		relForward := filepath.ToSlash(rel)

		if osutil.IsLink(d) {
			target, ok, err := t.linkTarget(srcRoot, srcPath, relForward, ctx)
			if ok {
				links = append(links, outputLink{path: destPath, rel: filepath.ToSlash(destRel), target: target})
			}

			return err
		}

		if t.verbatim.Matches(relForward) || isBinary(srcPath) {
			slog.Debug("file decision", "path", rel, "dest", destPath, "action", "verbatim")

			verbatim++

			return copyFile(srcPath, destPath)
		}

		slog.Debug("file decision", "path", rel, "dest", destPath, "action", "render")

		rendered++

		return t.renderFile(srcPath, destPath, relForward, ctx)
	})
	if walkErr != nil {
		return walkErr
	}

	if t.cfg.RejectEscapingPaths && len(t.PathWarnings) > 0 {
		errs := make([]error, len(t.PathWarnings))
		for i, w := range t.PathWarnings {
			errs[i] = w
		}

		return errors.Join(errs...)
	}

	if err := t.writeLinks(targetDir, links); err != nil {
		return err
	}

	slog.Debug("template execution complete",
		"template", t.Root,
		"dest", targetDir,
		"rendered", rendered,
		"verbatim", verbatim,
		"skipped", skipped,
	)

	return nil
}

type outputLink struct {
	path   string // absolute path of the link in the output
	rel    string // path relative to the output root
	target string // rendered target
}

// linkTarget returns the target of the symlink at srcPath, rendered like a file
// name. A link that does not resolve inside srcRoot is never read through: it is
// recorded in LinkWarnings and ok is false.
func (t *Template) linkTarget(srcRoot, srcPath, rel string, ctx map[string]any) (target string, ok bool, err error) {
	target, err = osutil.LinkTarget(srcRoot, srcPath)
	if linkErr, ok := errors.AsType[*osutil.LinkError](err); ok {
		slog.Debug("file decision", "path", rel, "action", "skip link", "error", err)

		linkErr.Path = path.Join(specs.TemplateDirFile, linkErr.Path)
		t.LinkWarnings = append(t.LinkWarnings, linkErr)

		return "", false, nil
	}

	if err != nil {
		return "", false, err
	}

	if t.verbatim.Matches(rel) {
		return target, true, nil
	}

	rendered, err := t.renderName(target, ctx)
	if err != nil {
		if !t.cfg.ContinueOnRenderError {
			return "", false, fmt.Errorf("rendering symlink target %s: %w", rel, err)
		}

		t.Warnings = append(t.Warnings, RenderWarning{Path: rel, Err: err, Preview: contentPreview([]byte(target))})

		return target, true, nil
	}

	return rendered, true, nil
}

// writeLinks creates the links once every file is in place, then removes each
// one that does not resolve inside targetDir and records it in LinkWarnings.
func (t *Template) writeLinks(targetDir string, links []outputLink) error {
	warn := func(link outputLink, err error) {
		t.LinkWarnings = append(t.LinkWarnings, &osutil.LinkError{Path: link.rel, Target: link.target, Err: err})
	}

	var created []outputLink

	for _, link := range links {
		if strings.TrimSpace(link.target) == "" {
			warn(link, fmt.Errorf("in the generated project: %w", specs.ErrSymlinkDangling))
			continue
		}

		slog.Debug("file decision", "dest", link.path, "action", "link", "target", link.target)

		if err := osutil.Symlink(link.target, link.path); err != nil {
			warn(link, err)
			continue
		}

		created = append(created, link)
	}

	for _, link := range created {
		if _, err := osutil.ResolveLink(targetDir, link.path); err != nil {
			if rmErr := os.Remove(link.path); rmErr != nil {
				return rmErr
			}

			warn(link, fmt.Errorf("in the generated project: %w", err))
		}
	}

	return nil
}

// pathSep stands in for the separators of a template-relative path while it
// renders. A file name cannot contain it.
const pathSep = "\x00"

// renderPath renders a template-relative path as a single template and returns
// one rendered segment per segment of rel. A separator inside a segment came
// from a value, not from the template.
func (t *Template) renderPath(rel string, ctx map[string]any) ([]string, error) {
	rendered, err := t.renderName(strings.ReplaceAll(rel, string(filepath.Separator), pathSep), ctx)
	if err != nil {
		return nil, err
	}

	return strings.Split(rendered, pathSep), nil
}

// renderName renders a file/directory path template using the configured delimiters.
func (t *Template) renderName(name string, ctx map[string]any) (string, error) {
	d := t.cfg.delims()

	tmpl, err := texttemplate.New("").
		Delims(d.Left, d.Right).
		Funcs(t.funcMap).
		Option("missingkey=error").
		Parse(name)
	if err != nil {
		return "", err
	}

	var buf strings.Builder
	if err := tmpl.Execute(&buf, ctx); err != nil {
		return "", err
	}

	return buf.String(), nil
}

// renderFile renders a text file's content using the configured delimiters.
// If the rendered content is whitespace-only, the destination file is not created.
// By default a parse or execution error aborts Execute with a wrapped error.
// When Config.ContinueOnRenderError is true the error is recorded as a RenderWarning
// and the file is copied verbatim instead.
func (t *Template) renderFile(srcPath, destPath, rel string, ctx map[string]any) error {
	info, err := os.Stat(srcPath)
	if err != nil {
		return err
	}

	data, err := os.ReadFile(srcPath)
	if err != nil {
		return err
	}

	d := t.cfg.delims()

	tmpl, err := texttemplate.New("").
		Delims(d.Left, d.Right).
		Funcs(t.funcMap).
		Option("missingkey=error").
		Parse(string(data))
	if err != nil {
		if t.cfg.ContinueOnRenderError {
			t.Warnings = append(t.Warnings, RenderWarning{Path: rel, Err: err, Preview: contentPreview(data)})
			return copyFile(srcPath, destPath)
		}

		return fmt.Errorf("parsing template %s: %w", rel, err)
	}

	var buf strings.Builder
	if err := tmpl.Execute(&buf, ctx); err != nil {
		if t.cfg.ContinueOnRenderError {
			t.Warnings = append(t.Warnings, RenderWarning{Path: rel, Err: err, Preview: contentPreview(data)})
			return copyFile(srcPath, destPath)
		}

		return fmt.Errorf("rendering template %s: %w", rel, err)
	}

	result := buf.String()
	if strings.TrimSpace(result) == "" {
		return nil // whitespace-only: skip
	}

	return writeFile(destPath, []byte(result), info.Mode())
}

// contentPreview returns the first ~80 characters of data for display in warnings.
func contentPreview(data []byte) string {
	const max = 80

	s := string(data)
	if len(s) > max {
		return s[:max]
	}

	return s
}

// isBinary reports whether the file should be copied verbatim rather than rendered.
// Only the first 512 bytes are examined. Two checks run in order:
//
//  1. http.DetectContentType: if the content is not a text/* type (e.g. image/jpeg,
//     application/pdf, application/octet-stream), the file is binary.
//  2. Null-byte / invalid-UTF-8 fallback: catches edge cases that DetectContentType
//     classifies as text/plain (e.g. a binary payload whose prefix looks like text).
func isBinary(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()

	buf := make([]byte, 512)
	n, _ := f.Read(buf)
	buf = buf[:n]

	if ct := http.DetectContentType(buf); !strings.HasPrefix(ct, "text/") {
		return true
	}

	if slices.Contains(buf, 0) {
		return true
	}

	return !utf8.Valid(buf)
}

func isBlank(s string) bool {
	return strings.TrimSpace(s) == ""
}

func copyFile(src, dst string) (err error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}

	info, err := os.Stat(src)
	if err != nil {
		return err
	}

	in, err := os.Open(src)
	if err != nil {
		return err
	}

	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode())
	if err != nil {
		return err
	}

	// A failed Close on a writable file can mean buffered data was not flushed,
	// so surface it when no earlier error already took precedence.
	defer func() {
		if cerr := out.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()

	if _, err = io.Copy(out, in); err != nil {
		return err
	}

	return os.Chmod(dst, info.Mode())
}

func writeFile(path string, data []byte, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}

	if err := os.WriteFile(path, data, mode); err != nil {
		return err
	}

	return os.Chmod(path, mode)
}
