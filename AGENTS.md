# Specs CLI

- **Binary:** `specs`
- **Module:** `github.com/specsnl/specs-cli`

Tooling and conventions follow
[`specsnl/specs-go-cli-template`](https://github.com/specsnl/specs-go-cli-template).

## Commands

**Every command runs through [Task](https://taskfile.dev).** Never invoke `docker compose`, `go`, or `npx`
directly — the Taskfile wraps Docker Compose services that pin the Go, golangci-lint, goreleaser and Node
versions, and set the shared build caches.

Run `task --list` for the full set. The ones used most:

| Command                | What it does                                                                                                             |
|------------------------|--------------------------------------------------------------------------------------------------------------------------|
| `task checkall`        | Every check below that reports: `tidy:check`, `lint`, `lint:docker`, `test`, `action:check`, `release:check`, `md:check` |
| `task tidy:check`      | `go mod tidy -diff` — fails if `go.mod`/`go.sum` are untidy                                                              |
| `task tidy`            | `go mod tidy`                                                                                                            |
| `task lint`            | `golangci-lint run` — the linters, and gofmt for unformatted files                                                       |
| `task lint:fix`        | `golangci-lint run --fix` — also rewrites unformatted files                                                              |
| `task fmt`             | `golangci-lint fmt` — format the Go code with gofmt                                                                      |
| `task lint:docker`     | `hadolint Dockerfile`                                                                                                    |
| `task test`            | `go test -race -tags=integration ./...`                                                                                  |
| `task test:update`     | Rewrite the golden files from the current output; read the diff                                                          |
| `task action:check`    | Test the GitHub Action in `action/` and check that `action/dist` is up to date                                           |
| `task action:build`    | Bundle `action/src` into `action/dist`; commit the result                                                                |
| `task md:check`        | markdownlint over every Markdown file                                                                                    |
| `task md:fix`          | Align Markdown tables, then apply autofixable rules                                                                      |
| `task build`           | Build `./specs` for this machine                                                                                         |
| `task release:check`   | Validate `.goreleaser.yml`                                                                                               |
| `task release:dry-run` | Build a snapshot release into `dist/`                                                                                    |
| `task image:smoke`     | Build the runtime image and run `test/image.bats` against it, as CI does                                                 |
| `task docs:preview`    | Build the static site and serve it over nginx at <http://localhost:8080>                                                 |

Run `task checkall` before pushing. CI also runs `task image:smoke`'s checks, on both architectures.

## Workflow

- **Always work on a branch off `main`.** Changes reach `main` through a pull request, merged with a merge
  commit.
- **One issue, one branch, one pull request.** Reference the issue in the PR description so it closes on merge.
- **Close the loop against the issue.** Before opening the PR, re-read the issue, tick the checkboxes the change
  satisfies, and say plainly in the PR what is left unticked and why.

## Releasing

Push a `v`-prefixed tag (`v1.2.0`, or `v1.2.0-rc.1` for a release candidate). The `Release` workflow publishes
the archives, the Homebrew casks and the container image; see
[docs/operations/release.md](./docs/operations/release.md).

The rulesets for `main` and for tags are in `.github/rulesets/`. GitHub does not read them from there: import them
under the repository's Settings → Rules → Rulesets after changing one.

## Conventions

- **Keep paired versions in step:** the golangci-lint image in `compose.yml` and `version` in `ci.yml`, and the
  `ghcr.io/gohugoio/hugo` tag in `compose.yml` and `hugo-version` in `docs.yml`.

- **Template delimiters:** the default delimiters are `{{` and `}}`. Always include a space
  after the opening delimiter and before the closing delimiter.
  Write `{{ .Variable }}`, `{{ if .Flag }}`, never `{{.Variable}}`.
  When a template uses custom delimiters (via `__delimiters` in `project.yaml`), follow the
  same spacing convention for whatever pair is configured.

- **Pipe operator:** always use the pipe operator to pass a value into a function.
  Write `{{ .Name | toKebabCase }}`, never `{{ toKebabCase .Name }}`.
  For chained transforms: `{{ .Name | toSnakeCase | toUpperCase }}`.

- **Code changes require tests, docs, and README updates:** whenever code is added, removed,
  or updated, the following must happen in the same change:
  - **Tests** — add or update `*_test.go` files covering the changed behaviour.
  - **Docs** — update the relevant file(s) under `docs/content/` if the change affects
    package structure, data flows, CLI flags, configuration, file-handling behaviour, or
    any documented design decision. The actual docs live at
    `docs/content/docs/architecture/` (internal) and `docs/content/docs/` (user-facing);
    the paths in the table below are shortcuts — always resolve them under `docs/content/`.
    _This step is mandatory and must not be skipped, even for "internal" fixes._
  - **README** — update `README.md` if the change affects anything user-facing: commands,
    flags, template syntax, source formats, functions, or storage layout.

- **Golden files:** `internal/util/output` asserts its rendering against
  `internal/util/output/testdata/*.golden`. Run `task test` to check them and `task test:update`
  to rewrite them from the current output. Read the resulting diff before committing it — that
  diff is the rendering change, and accepting it blindly defeats the point of the files.
  Rendering is pinned to an explicit environment (`goldenPlain` / `goldenColour` in
  `golden_test.go`) so the bytes are the same under a terminal and in CI.

## Package layout

The annotated tree is in [overview.md](./docs/content/docs/architecture/overview.md#package-structure).

## Documentation

Architecture documentation lives in the `docs/` directory.

| File                                                                                                         | Description                                                                            |
|--------------------------------------------------------------------------------------------------------------|----------------------------------------------------------------------------------------|
| [docs/content/docs/architecture/overview.md](./docs/content/docs/architecture/overview.md)                   | Package structure, CLI tree, data flows                                                |
| [docs/content/docs/architecture/template-engine.md](./docs/content/docs/architecture/template-engine.md)     | Template engine: delimiters, verbatim copy, conditional files, file permissions, hooks |
| [docs/content/docs/architecture/computed-values.md](./docs/content/docs/architecture/computed-values.md)     | Computed values: post-prompt derived context keys                                      |
| [docs/content/docs/architecture/library-decisions.md](./docs/content/docs/architecture/library-decisions.md) | Library choices and rationale                                                          |
| [docs/content/docs/architecture/output.md](./docs/content/docs/architecture/output.md)                       | Output: the stdout/stderr contract, the Writer interface, colour, golden tests         |
| [docs/operations/release.md](./docs/operations/release.md)                                                   | Release pipeline: GoReleaser, GitHub Releases, Homebrew, CI/CD                         |
