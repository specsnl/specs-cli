---
name: executing-commands
description: Rules for executing commands safely inside the project.
applyTo: "**"
---

# Repository Execution Rules

## Execution Model

Use the Taskfile tasks for building and testing. Other commands (e.g. `git`, file manipulation,
installing host tools) may run locally on the host.

| Operation                           | How to run                |
|-------------------------------------|---------------------------|
| Run every check                     | `task checkall`           |
| Run tests                           | `task test`               |
| Tidy the Go modules                 | `task tidy`               |
| Rewrite the golden files            | `task test:update`        |
| Build the binary                    | `task build`              |
| Check the runtime image             | `task image:smoke`        |
| Lint the Dockerfile                 | `task lint:docker`        |
| Check the GitHub Action             | `task action:check`       |
| Bundle the GitHub Action            | `task action:build`       |
| Check Markdown style                | `task md:check`           |
| Fix Markdown (tables + autofixable) | `task md:fix`             |
| Re-record a documentation GIF       | `task demo:record:<tape>` |
| Anything else                       | Run locally on the host   |

Never call `docker` or `docker compose` directly — use the Taskfile tasks above.

To list all available tasks:

```shell
task --list
```

## Container Context

`task test:update` rewrites `internal/util/output/testdata/*.golden` from what the renderer
produces now. Never run it to make a red test green without reading the diff first — that diff
*is* the rendering change.

`task test` and `task build` execute inside the `go-builder` Docker Compose service. This
service is a one-off container (`--rm`) under the `build` profile — it does not need to be
started before use. `task test` runs the integration tests too, with the race detector on.

Before any other service, Task runs `volume-init`, which creates the cache directories in the shared
volume and hands them to the host user. It runs with `--rm` and at most once per invocation, so a run
leaves no stopped containers behind and tasks can run side by side. `task cleanup` takes down
whatever is left of the project — containers and networks, but not the `cache` volume. It also runs
`git clean -xd --force`, which deletes every untracked and ignored file.

`task demo:record:<tape>` re-records `docs/demo/<tape>.tape` into `docs/static/demo/<tape>.gif`
inside the `vhs` Docker Compose service under the `demo` profile. It needs network access and
the Docker socket, and it always dirties the working tree — the same tape never produces
identical bytes twice, so only re-record when the recorded output actually changed. See
[Demo Recordings](../../docs/content/docs/architecture/demo.md).

`task image:smoke` builds the Dockerfile's `debian` stage and runs `test/image.bats` against it,
inside the `bats` Docker Compose service under the `image` profile. That service drives the host's
daemon through `docker-socket-proxy`, so the repository and `TMPDIR` are mounted at the same paths
inside it as on the host — the tests bind-mount those paths, and the daemon resolves them on the
host. CI runs the same suite, installing bats with `bats-core/bats-action` instead.

`task lint:docker` runs hadolint over the `Dockerfile` inside the `hadolint` Docker Compose service
under the `lint` profile. The rules it skips are in `.hadolint.yml` at the repository root. CI runs
the task itself in the `dockerfile-lint` job of `.github/workflows/ci.yml`, so the hadolint version
is pinned once, in `compose.yml`.

`task action:check` and `task action:build` run npm in `action/`, inside the `node` Docker Compose service
under the `action` profile. `action/dist/index.cjs` is built and committed: rebuild it after every change to
`action/src` or its packages. CI checks it in the `action-bundle` job of `.github/workflows/ci.yml`.

`task md:check` and `task md:fix` run `markdownlint-cli2` (and, for fixes,
`markdown-table-formatter`) inside the `node` Docker Compose service under the `markdown`
profile. The same checks run in CI via `.github/workflows/md.yml`.

Do not use `task dc:run:go-builder` unless no suitable task exists for the operation. Prefer
creating or extending a task in `Taskfile.dist.yml` instead.
