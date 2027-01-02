---
title: Overview
weight: 1
---

## Goals

- Fix all known correctness bugs from the original boilr v1
- Replace the prompt layer with huh (Charm)
- Replace output styling with lipgloss
- Use configurable template delimiters (default `{{ }}`)
- Replace `project.json` with `project.yml`
- Add hooks, `--values`/`--arg`, XDG config, `.specsverbatim`, conditional files
- Add computed values (post-prompt derived context keys)
- Add `specs use` one-step command
- Maintain backward compatibility with v1 templates

---

## Package Structure

```text
specs-cli/
├── main.go                       # main() — XDG init, cmd.Execute()
├── go.mod
├── action.yml                    # the GitHub Action that installs a released specs
├── docs/
│   ├── content/                  # the documentation site (Hugo)
│   ├── demo/                     # VHS tapes — one per documentation GIF
│   ├── i18n/en.yaml              # the footer's "Made by specs.nl" line
│   ├── layouts/_partials/        # the Hextra theme overrides
│   └── static/demo/              # the recorded GIFs, served at /demo/<name>.gif
└── internal/
    ├── specs/                    # global config & constants
    │   ├── configuration.go      # XDG paths, file name constants
    │   └── errors.go             # sentinel errors
    ├── cmd/                      # one file per Cobra command
    │   ├── root.go
    │   ├── app.go                # App struct, shared dependencies
    │   ├── use.go                # specs use <source> <target-dir>
    │   ├── origin.go             # the Origin of a source or a registered template
    │   ├── template.go           # specs template subcommand group
    │   ├── template_download.go
    │   ├── template_save.go
    │   ├── template_use.go       # --values, --arg, --no-hooks
    │   ├── template_list.go
    │   ├── template_validate.go
    │   ├── template_rename.go
    │   ├── template_delete.go
    │   ├── template_update.go
    │   ├── template_upgrade.go
    │   └── version.go
    ├── registry/                 # on-disk template store operations
    │   └── registry.go           # Entry, UpgradeResult, Load(), Upgrade()
    ├── template/                 # template loading & execution engine
    │   ├── template.go           # Get(), Execute(), configurable delimiters
    │   ├── links.go              # CheckLinks() — rejects a cloned template with out-of-bounds symlinks
    │   ├── context.go            # project.yml parsing, LoadProjectFile(), referenced defaults, computed values
    │   ├── verbatim.go           # .specsverbatim loading & matching
    │   ├── functions.go          # FuncMap (custom + Sprout)
    │   ├── specsregistry.go      # custom Sprout registry (hostname, password, etc.)
    │   ├── analysis.go           # AST-based conditional variable analysis
    │   ├── cond.go               # Cond interface and implementations
    │   ├── origin.go             # Origin — repository, commit and version, exposed as __template
    │   ├── metadata.go           # Metadata struct, JSONTime, LoadMetadata(), SaveMetadata()
    │   ├── status.go             # TemplateStatus — status caching (stale + version + local/remote)
    │   └── validate.go           # template validation helpers
    ├── hooks/                    # hook execution
    │   └── hooks.go              # Load(), Run(), context → env vars
    ├── host/                     # source URL parsing
    │   └── source.go             # owner/repo, HTTPS URL, SSH URL, local path; PublicName()
    └── util/
        ├── exit/                 # exit codes
        ├── git/                  # go-git wrapper, SSH auth, remote check
        ├── osutil/               # file operations (CopyDir, ResolveLink, LinkTarget, Symlink)
        ├── output/               # Writer implementations, table renderer, slog setup, IsTTY
        ├── validate/             # Name() validator and argument validators
        └── values/               # --values file (JSON/YAML) + --arg flag parsing
```

`docs/demo/` holds the VHS tapes behind the documentation GIFs — see
[Demo Recordings](/docs/architecture/demo/) for how re-recording works and why the GIFs are snapshots rather
than tests.

The site uses the Hextra theme and overrides two of its templates:

- `custom/head-end.html` holds only CSS: the `--primary-*` variables that give the site the
  specs.nl blue, and an underline on the footer link.
- `shortcodes/card.html` is Hextra's card with two changes. A page-relative `link` resolves through
  the page's `GetPage`, so a card with `link="use"` on the commands index points at
  `/docs/commands/use/`. The card body also uses `hx:mt-0` instead of `hx:mt-auto`, so the title stays
  at the top of a card that is taller than its content.

Everything else is configuration: `params.footer` in `hugo.toml` turns on Hextra's copyright line
and turns off "Powered by Hextra", and `i18n/en.yaml` supplies its text. A copied theme template no
longer follows upstream, so after a Hextra upgrade, diff `card.html` against the new version of
the theme's file and apply the two changes again.

---

## CLI Command Tree

```text
specs [--version|-v]
      [--debug]                             enable debug output
      [--safe-mode]                         disable env/filesystem template functions + hooks
      [--no-env-prefix]                     disable SPECS_ prefix on hook env vars
      [--non-interactive]                   never prompt; fail naming the missing values
      [--output/-o pretty|json]             output format (default: pretty)
│
├── use <source> <target-dir>               one-step, no registry entry
│     [--values file.yaml|json]
│     [--arg Key=Value]...
│     [--use-defaults]
│     [--no-hooks]
│
├── template
│   ├── download [--force] <source> <name>
│   ├── save     [--force] <path> <name>
│   ├── use      <name> <target-dir>
│   │     [--values file.yaml|json]
│   │     [--arg Key=Value]...
│   │     [--use-defaults]
│   │     [--no-hooks]
│   ├── list|ls
│   ├── update   [name]                     refresh status cache (all if no name)
│   ├── upgrade  [name]                     re-clone remote / re-copy local to latest (all if no name)
│   ├── delete|remove|rm|del <name>...
│   ├── validate <path>
│   └── rename|mv <old> <new>
│
├── init    [--force]
└── version [--dont-prettify]
```

### `specs use <source> <target-dir>`

One-step command — downloads, executes, discards. No registry entry created.

| Format                | Example                                               |
|-----------------------|-------------------------------------------------------|
| GitHub shorthand      | `Ilyes512/boilr-laravel-project`                      |
| GitHub with branch    | `Ilyes512/boilr-laravel-project:main`                 |
| Full HTTPS URL        | `https://github.com/Ilyes512/boilr-laravel-project`   |
| SCP-style SSH         | `git@github.com:Ilyes512/boilr-laravel-project`       |
| SSH URL               | `ssh://git@github.com/Ilyes512/boilr-laravel-project` |
| Local path (explicit) | `file:./my-template`                                  |
| Local path (implicit) | `./my-template` or `/absolute/path`                   |

**Source validation rules** (enforced at parse time, before any network call):

- **GitHub shorthand** — owner and repo must match GitHub's naming rules: alphanumeric, dots,
  hyphens, underscores; must start and end with an alphanumeric character; max 39 chars for
  owner, 100 for repo; exactly one `/` separator. Branch (if given) must be non-empty, contain
  no whitespace, and must not include `..`.
- **HTTPS / SSH URLs** — must have a non-empty host and a path with at least two non-empty
  segments (`/owner/repo`).

SSH clones are authenticated automatically via SSH agent or standard key files
(`~/.ssh/id_ed25519`, `id_rsa`, `id_ecdsa`). Host key verification uses `~/.ssh/known_hosts`.

---

## Template Structure

```text
<template-root>/
├── project.yml              # variable schema, defaults, optional inline hooks
├── .specsverbatim            # verbatim-copy glob patterns (opt-out from rendering)
├── __metadata.json           # written by specs on download/save
├── __status.json             # update-status cache (remote or local source; written by specs template list/update)
├── hooks/                    # script-based hooks (mutually exclusive with hooks: in project.yml)
│   ├── pre-use.sh
│   └── post-use.sh
└── template/
    ├── {{ if .UseSonarQube }}sonar-project.properties{{ end }}
    ├── composer.json
    ├── composer.lock         # matched by .specsverbatim → verbatim copy
    └── .github/
        └── workflows/
            └── ci.yml        # configure __delimiters: "[[ ]]" to pass ${{ }} through untouched
```

---

## Configuration

```text
$XDG_CONFIG_HOME/specs/          (default: ~/.config/specs/)
└── templates/
    └── <name>/
        ├── project.yml
        ├── .specsverbatim
        ├── __metadata.json
        ├── __status.json
        ├── hooks/
        └── template/
```

---

## Data Flow — `specs template use`

```mermaid
flowchart TD
    A[validate args & flags] --> B[check registry initialised + name exists]
    B --> C["template.Get(registry/name)\nparses project.yml, resolves referenced defaults,\nloads .specsverbatim, analyses AST for conditionals"]
    C --> D["hooks.Load(templateRoot, rawConfig)"]
    D --> D2["resolveSelectDefaults — selects take their first option"]
    D2 --> E["merge --values + --arg overrides into context\n(--arg typed by the schema default)"]
    E --> F["huh form: iterative prompting by dependency layer\n(condition gates and referenced defaults)"]
    F --> F2["ReferencedDefaults.Resolve — render referenced defaults\nthat were not given against the final values"]
    F2 --> G["ApplyComputed — resolve computed: values post-prompt"]
    G --> H["hooks.Run(pre-use) if defined"]
    H --> I["Execute(tmpDir) — render template/ into temp dir\n(rendered path outside: skipped, or an error for a cloned template)"]
    I --> J["osutil.CopyDir(tmpDir → targetDir)\nsymlinks recreated as symlinks"]
    J --> K["hooks.Run(post-use, env=SPECS_-prefixed context)"]
    K --> L[output success]
```

---

## Data Flow — `specs use <source> <target>`

```mermaid
flowchart TD
    A[parse source format] --> B{source type?}
    B -->|github shorthand / URL| C["git.Clone(tmpDir, url)"]
    C --> CL{"template.CheckLinks:\nsymlink leaves template/?"}
    CL -->|yes| Abort["abort — nothing written"]
    CL -->|no| E
    B -->|local path| D["osutil.CopyDir(local path → tmpDir)\nout-of-bounds symlinks skipped with a warning"]
    D --> E["template.Get(tmpDir)"]
    E --> F[same flow as specs template use]
    F --> G[discard tmpDir — no registry entry]
```

---

## Template Execute — File Walk

```mermaid
flowchart TD
    A["filepath.WalkDir(template/)"] --> B{ignoredFile?}
    B -->|yes| Skip1[skip]
    B -->|no| C[render path as template]
    C --> D{parse or execution error?}
    D -->|"yes — fail-fast"| Abort0[return error naming the source path]
    D -->|"yes — --continue-on-error"| Skip2["skip dir tree — RenderWarning"]
    D -->|no| E{any template segment empty?}
    E -->|yes| Skip3[skip dir tree]
    E -->|no| P{"filepath.IsLocal(rendered path)?"}
    P -->|no| Skip6["skip dir tree — PathWarning\n(cloned template: Execute returns an error)"]
    P -->|yes| F{is directory?}
    F -->|yes| Mkdir[os.MkdirAll]
    F -->|no| L{is symlink?}
    L -->|yes| L1{resolves inside template/?}
    L1 -->|no| Skip5[skip — LinkWarning]
    L1 -->|yes| L2["render target like a file name\nqueue link — created after the walk"]
    L -->|no| G{matches .specsverbatim?}
    G -->|yes| Copy1[copy verbatim]
    G -->|no| H{isBinary?}
    H -->|yes| Copy2[copy verbatim]
    H -->|no| I[render content as template]
    I --> J{whitespace-only result?}
    J -->|yes| Skip4[skip — do not create file]
    J -->|no| Write[write to dest]
```

---

## Context Resolution

```mermaid
flowchart TD
    A[load project.yml] --> B["strip computed: and hooks: sections from user input map"]
    B --> C["resolve referenced defaults\n(topological sort on template expressions in string defaults)"]
    C --> C2["selects take their first option"]
    C2 --> D[merge --values file overrides]
    D --> E[merge --arg flag overrides]
    E --> F["iterative prompting via huh\n(unreferenced variables skipped entirely;\nreferenced defaults rendered again before each pass)"]
    F --> F2["render referenced defaults not given again\nagainst the final inputs"]
    F2 --> G["resolve computed: values post-prompt\n(topological sort; each result merged before next)"]
    G --> H["run hooks with full context\n(user inputs + computed values)"]
    H --> I["Execute — render template files"]
```

---

## Error Handling (`internal/specs/errors.go`)

Sentinel errors are declared in `internal/specs/errors.go` and should always be wrapped with `%w`
so that callers can use `errors.Is` to distinguish them:

| Sentinel                     | Kind string                 | Raised when                                                                                            |
|------------------------------|-----------------------------|--------------------------------------------------------------------------------------------------------|
| `ErrTemplateNotFound`        | `template_not_found`        | Named template does not exist in the registry                                                          |
| `ErrTemplateAlreadyExists`   | `template_already_exists`   | Template name is already in use (save/download/rename without `--force`)                               |
| `ErrTemplateDirMissing`      | `template_dir_missing`      | Template root exists but has no `template/` subdirectory                                               |
| `ErrBothHookSources`         | `both_hook_sources`         | Both inline hooks and a `hooks/` directory are present                                                 |
| `ErrAmbiguousProjectFile`    | `ambiguous_project_file`    | Both `project.yaml` and `project.yml` exist in the template root                                       |
| `ErrInvalidDelimiters`       | `invalid_delimiters`        | `__delimiters` in `project.yaml` is malformed                                                          |
| `ErrProjectFileMissing`      | `project_file_missing`      | No `project.yaml`, `project.yml`, or `project.json` found                                              |
| `ErrLocalSource`             | `local_source`              | Local path given to a command that requires a remote URL                                               |
| `ErrInvalidComputedDef`      | `invalid_computed_def`      | `computed:` entry in `project.yaml` has wrong type, value type mismatch, or key conflict               |
| `ErrCyclicDependency`        | `cyclic_dependency`         | Cycle detected among computed or referenced-default keys                                               |
| `ErrInvalidSpecsVersion`     | `invalid_specs_version`     | `__specs__version` in `project.yaml` is not a string or not a parseable semver constraint              |
| `ErrSpecsVersionUnsatisfied` | `specs_version_unsatisfied` | Running CLI version does not satisfy the template's `__specs__version` constraint                      |
| `ErrReservedVariableName`    | `reserved_variable_name`    | A variable or computed name uses the reserved `__` prefix without being a recognised configuration key |
| `ErrCannotPrompt`            | `cannot_prompt`             | A value is missing and cannot be asked for: stdin is not a terminal, or `--non-interactive` is set     |

`specs.KindOf(err error) string` returns the stable kind string for any error in the chain,
or `""` when no known sentinel is wrapped.

---

## Output System (`internal/util/output`)

All user-facing output goes through the `output.Writer` interface, on the rule that **stdout carries
the product and stderr the narration**: `Table` and `WriteResult` write the answer a caller would
redirect or pipe, while `Info`, `Warn`, `Error` and `WriteErr` narrate on stderr. Two
implementations are selected at startup via `--output`: `PrettyWriter` (lipgloss-styled text) and
`JSONWriter` (NDJSON, useful for scripting or CI pipelines) — genuinely NDJSON, one object per
line, for a table as much as for a single result.

See [Output](/docs/architecture/output/) for the full contract, the colour and width decisions and the golden-file tests.

---

## Logging

`specs` uses `log/slog` for structured diagnostic output. All packages emit logs via the
package-level `slog.Debug/Info/Warn/Error` functions, which route through the global default
logger.

`slog` is a **debug-only diagnostic channel** on **stderr** — silent on a normal run, and distinct
from the two `output.Writer` formats (`pretty`/`json`) that produce user-facing output on stdout.
Do not use `slog` for user-facing reporting; use `output.Writer`.

That silence is **enforced, not conventional**. `output.LevelSilent` is `slog.LevelError + 1`, above
every level slog defines, and it is the level a run without `--debug` gets — so a `slog.Info` or
`slog.Warn` added anywhere in the tree still writes nothing. It does not depend on every log point
happening to be `Debug`.

### One constructor, called twice

`output.SetupLogger(w io.Writer, format Format, debug bool) *slog.LevelVar` is the only place a
handler is built. It installs the process-wide default and returns the `LevelVar` gating it:

| Caller              | Stream              | Why                                                                                                                          |
|---------------------|---------------------|------------------------------------------------------------------------------------------------------------------------------|
| `NewApp()`          | `os.Stderr`         | Cobra parses persistent flags only after the tree is built, so a failure before that still needs a logger. Silent, `pretty`. |
| `PersistentPreRunE` | `cmd.ErrOrStderr()` | The flags are now resolved. Writing to the command's own stderr is what lets a test assert on `--debug` output.              |

### Flags

| Flag                        | Effect                                                                         |
|-----------------------------|--------------------------------------------------------------------------------|
| *(neither)*                 | Level `LevelSilent` — nothing is emitted at any level                          |
| `--debug`                   | Level `Debug`, text records on stderr                                          |
| `--debug` + `--output=json` | Level `Debug`, JSON records on stderr, so that stream is JSON all the way down |

`--output` alone does not change logging: without `--debug` there is nothing to format.

### Log points

| Package             | Function             | Level | Attributes                                                                                 |
|---------------------|----------------------|-------|--------------------------------------------------------------------------------------------|
| `internal/template` | `Get`                | Debug | `template`, `keys`, `computed`                                                             |
| `internal/template` | `Execute`            | Debug | `path`, `dest`, `action` (render/verbatim/skip)                                            |
| `internal/template` | `Execute`            | Debug | `template`, `dest`, `rendered`, `verbatim`, `skipped` (summary)                            |
| `internal/template` | `ApplyComputed`      | Debug | `key`, `source`="computed"                                                                 |
| `internal/hooks`    | `Hooks.Run`          | Debug | `trigger`, `commands`, `command`                                                           |
| `internal/cmd`      | `executeTemplate`    | Debug | `key`, `source` (values_file/arg_flag/default/prompt) — one log per key, final source only |
| `internal/registry` | `Upgrade`            | Debug | `template`, `repo`, `branch`, `target_ref`, `latest_version`                               |
| `internal/util/git` | `Clone`              | Debug | `repo`, `dest`, `branch` (start and complete)                                              |
| `internal/util/git` | `Describe`           | Debug | `dest`, `commit`, `version` (or `error` on failure)                                        |
| `internal/util/git` | `CheckRemoteContext` | Debug | `repo`, `branch`, `dest`, `up_to_date`, `latest_version`, `error_kind`                     |
| `internal/util/git` | `CheckLocalSource`   | Debug | `source`, `saved_commit`, `saved_version`, `up_to_date`, `latest_version`, `error_kind`    |

### Consistent attribute keys

| Key        | Meaning                                                                                   |
|------------|-------------------------------------------------------------------------------------------|
| `template` | Registered template name (e.g. `"minimal"`) — primary user identifier                     |
| `path`     | Template-relative source path of a file (e.g. `"src/foo.go"`)                             |
| `dest`     | Absolute destination path on the filesystem                                               |
| `repo`     | Remote repository URL                                                                     |
| `branch`   | Git branch or tag ref                                                                     |
| `commit`   | Full git commit SHA                                                                       |
| `version`  | git-describe-style version string                                                         |
| `trigger`  | Hook trigger name (`pre-use`, `post-use`)                                                 |
| `key`      | Context variable name                                                                     |
| `source`   | How a context value was provided (`default`/`prompt`/`values_file`/`arg_flag`/`computed`) |
| `action`   | File decision (`render`/`verbatim`/`skip`)                                                |
| `error`    | Underlying error (formatted as `%v`)                                                      |

### Example: structured debug output

```sh
# Text handler (default with --debug):
specs --debug template use minimal ./out

# NDJSON handler (--debug + --output=json):
specs --debug --output=json template ls 2>debug.ndjson
```

`--output=json` controls the **data** format on stdout; `--debug` + `--output=json` controls
the **log** format on stderr. The two streams are independent.

---

## Hooks Execution

```go
// internal/hooks/hooks.go

type Hooks struct {
    PreUse    []string // each entry: single command or multiline bash script
    PostUse   []string
    EnvPrefix string   // prefix prepended to each context key in the env (e.g. "SPECS_")
}

// Load reads hook definitions from templateRoot.
// Sources (mutually exclusive — error if both are present):
//   - Inline: the "hooks" key in projectConfig (parsed from project.yml)
//   - Directory: hooks/pre-use.sh and hooks/post-use.sh under templateRoot
func Load(templateRoot string, projectConfig map[string]any, envPrefix string) (*Hooks, error)

// Run executes each command via bash -c.
// ctx is injected as SPECS_-prefixed uppercase env vars: ProjectName → SPECS_PROJECTNAME.
// {{ }} expressions in hook commands are rendered against ctx before execution.
// Stops and returns error on first non-zero exit.
func (h *Hooks) Run(trigger, cwd string, ctx map[string]any, funcMap template.FuncMap, delims specs.Delimiters) error
```

---

## Packages Added / Changed vs boilr v1

| Package                  | Status      | Change                                                                                                                                                                                |
|--------------------------|-------------|---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `internal/specs`         | **new**     | XDG paths, file name constants, sentinel errors, `KindOf()` (replaces `pkg/boilr`)                                                                                                    |
| `internal/registry`      | **new**     | on-disk template store: `Entry`, `Load()`, `Upgrade()`                                                                                                                                |
| `internal/cmd`           | updated     | new `use.go`, `template_update.go`, `template_upgrade.go`, iterative conditional prompting; no longer reads project files or `__metadata.json` directly                               |
| `internal/template`      | updated     | configurable delimiters (default `{{ }}`), `context.go`, `verbatim.go`, conditional skip, AST analysis, status; exports `LoadProjectFile()`, `LoadMetadata()`, `SaveMetadata()`       |
| `internal/hooks`         | **new**     | hook loading and execution                                                                                                                                                            |
| `internal/util/output`   | updated     | lipgloss-based logger + table renderer; `WriteErr` with JSON `error_kind` for known sentinels (replaces tlog + tabular)                                                               |
| `internal/util/values`   | **new**     | `--values` file (JSON/YAML) and `--arg` flag parsing; `Convert()` types an `--arg` value by the schema default                                                                        |
| `internal/host`          | updated     | source format parsing (owner/repo, HTTPS, SSH, local path)                                                                                                                            |
| `pkg/prompt`             | **removed** | replaced by `huh`                                                                                                                                                                     |
| `pkg/util/tlog`          | **removed** | replaced by `internal/util/output`                                                                                                                                                    |
| `pkg/util/tabular`       | **removed** | replaced by `internal/util/output`                                                                                                                                                    |
| `pkg/util/exec`          | **removed** | no longer needed (hooks use `os/exec` directly)                                                                                                                                       |
| `internal/util/exit`     | unchanged   |                                                                                                                                                                                       |
| `internal/util/git`      | updated     | SSH auth, `CheckRemoteContext()` (context-aware), `CheckLocalSource()` (local-path status), `Describe()` for status tracking; `RemoteCheckResult.Err()` returns typed sentinel errors |
| `internal/util/osutil`   | updated     | `CopyDir()` recursive copy that recreates in-bounds symlinks and skips the rest; `ResolveLink()` symlink bounds check                                                                 |
| `internal/util/validate` | updated     | `Name()` validator (alphanumeric + hyphens + underscores)                                                                                                                             |
