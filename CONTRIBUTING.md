# Contributing to tofuops

This guide lists the commands, documentation rules, required checks and release rules you follow to land a change, so your first pull request passes every gate on the first try.

## Set up

Install Go 1.27 or newer, `pre-commit`, `golangci-lint` (the repository script runs the pinned version when no binary is present), `actionlint`, `semgrep` and `tofu`. Install the two git hook types once per clone:

```bash
pre-commit install --hook-type pre-commit --hook-type commit-msg
```

The hooks live in `.pre-commit-config.yaml`: `gofmt` formatting, `go build ./...`, `go vet ./...`, the pinned golangci-lint, `go test -race ./...`, the `docs-gate` hook, semgrep with the project rules and the `commit-msg` conventional-commit check. Never bypass a hook with `git commit --no-verify`.

## Local gates

Run the same gates CI runs before you push:

```bash
gofmt -l .
go build ./...
go vet ./...
go test -race ./...
./scripts/run-golangci-lint.sh ./...
TOFUOPS_SEMGREP_PACKS=1 ./scripts/run-semgrep.sh
actionlint .github/workflows/*.yml
go test ./internal/docscheck/... -v
pre-commit run --all-files
```

`make check` runs the format, vet, lint and test targets; `make sast` runs semgrep with the registry packs.

## Documentation in the same pull request

Documentation is a primary deliverable of this public project, not a follow-up. A behaviour change updates the affected documents in the same pull request: every new command, flag or environment variable in `docs/user/commands.md`, every configuration field in `docs/user/configuration.md`, every check ID in `docs/user/checks.md` (regenerated with `tofuops check --list --markdown`), and the affected developer documents under `docs/developer/`. A pull request that changes behaviour without its documentation is incomplete.

Write in English, open each user-facing document with one paragraph stating what the reader will accomplish, and leave no unfinished markers or placeholder text in shipped docs.

## Documentation gates

`internal/docscheck` turns the documentation mandate into tests that run in `go test ./...`:

- fenced `tofuops` commands in `README.md` name registered commands and flags;
- `docs/user/commands.md` covers every subcommand, every flag and every environment variable the code references;
- `docs/user/configuration.md` covers every configuration field, and its fenced YAML example loads with `config.LoadBytes`;
- `docs/user/checks.md` equals `tofuops check --list --markdown` byte for byte;
- shipped documents carry no placeholder markers, and every relative link resolves to a file and anchor;
- `docs/adr/` holds one decision record per design decision with the Status, Context, Decision and Consequences headings;
- `docs/developer/testing.md` states the Gemini action pin of the workflow, `docs/developer/releasing.md` matches the release flow, and `CHANGELOG.md` keeps an `Unreleased` section.

The gates run in `go test -race ./...`, in the CI `docs` job (`go test ./internal/docscheck/... -v`) and in the pre-commit `docs-gate` hook. Fix the document or the binary; never weaken a gate.

## Required checks

Every pull request must pass these workflows and jobs before merge:

| Check | What it verifies |
|-------|------------------|
| `lint-test` | `go build ./...`, `go vet ./...`, `go test -race -coverprofile=coverage.out ./...`, golangci-lint at the pinned version and `actionlint` over `.github/workflows/*.yml`. |
| `pre-commit` | `pre-commit validate-config` and `pre-commit run --all-files` for the hygiene hooks CI does not run elsewhere. |
| `build-matrix` | Cross-compiles `CGO_ENABLED=0` for linux, darwin and windows on amd64 and arm64. |
| `sast` | Semgrep with `.semgrep/rules.yml`, `p/golang` and `p/secrets`. |
| `docs` | `go test ./internal/docscheck/... -v`, unconditionally on every pull request and push. |

`actionlint` runs inside `lint-test`; there is no separate `workflow-lint` job. The Gemini code review (`.github/workflows/code-review.yml`, job `gemini-review`) comments on every pull request that can receive repository secrets, and CodeQL (`.github/workflows/codeql.yml`) analyses Go on every pull request and push to `main`.

Triage every bot and human suggestion on your pull request as described in [AGENTS.md](AGENTS.md): implement it or reject it with a technical reason, reply on each thread and resolve it.

## Commits and releases

Conventional Commits are mandatory because the release pipeline derives the version from them. Every commit subject matches `^(feat|fix|docs|refactor|test|perf|build|ci|chore|revert)(\(.+\))?: .+`, validated by the `commit-msg` hook.

- A merge to `main` publishes an automatic patch release: everything that is not a feature or a breaking change bumps the patch version.
- `feat` bumps the minor version (`v0.3.4` becomes `v0.4.0`).
- A breaking change — `type!:` in the subject or a `BREAKING CHANGE:` footer — bumps the major version (`v0.3.4` becomes `v1.0.0`).
- A merged pull request labelled `release:minor` or `release:major` overrides the derived bump; major wins when both labels are present.

Write the subject for the change itself: a feature that lands as `chore:` ships as a patch release. Every change reaches `main` through a branch and a pull request, never a direct push, and the pull request description lists the files changed and the commands run.
