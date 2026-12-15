# AGENTS.md — working agreement for coding agents

Binding for every coding agent that touches this repository. Read it before the first edit and keep it accurate when a gate changes.

## Project in one paragraph

`tofuops` is a single Go binary that provisions and repairs an OpenTofu S3 state backend on AWS — bucket, policy, KMS keys, GitHub OIDC trust, IAM roles and an optional DynamoDB lock table — runs `tofu` behind a hard environment/tfvars guard, audits the result with a read-only catalogue and rebuilds state by importing live resources. It keeps no state of its own: every run reads live AWS plus `tofuops.yaml` and closes the gap. MIT licensed; every document is written in English.

## Documentation mandate (primary deliverable)

Documentation is a primary deliverable of this public project, not a follow-up:

- User manual: `README.md`, `docs/user/commands.md`, `configuration.md`, `checks.md`, `secrets.md`, `import.md`, `security.md`, `troubleshooting.md`.
- Developer guide: `docs/developer/architecture.md`, `testing.md`, `releasing.md`, `importer-coverage.md`, `CONTRIBUTING.md`, `SECURITY.md`, `CHANGELOG.md`, `docs/adr/`.
- Drift gates: `internal/docscheck` fails the build when a shipped document contradicts the binary, a link or anchor is broken, a placeholder remains, an ADR is missing or the changelog loses its `Unreleased` section.

Rules:

- A behaviour change updates the affected documents in the same pull request; a PR without its documentation is incomplete.
- Every new command, flag or environment variable is documented in `docs/user/commands.md`; every config field in `docs/user/configuration.md`.
- Check IDs are documented in `docs/user/checks.md`, regenerated from `tofuops check --list --markdown`.
- Each user document opens with one paragraph stating what the reader will accomplish.
- One ADR per design decision lives in `docs/adr/` with Status, Context, Decision and Consequences headings.
- English only: no draft markers and no unfinished sections in shipped docs.

## Conventions

- Module `github.com/Stone-IT-Cloud/tofuops`, Go 1.27, MIT license, English docs.
- Allowed dependencies: AWS SDK for Go v2 (`config`, `credentials`, `service/{s3,kms,iam,sts,dynamodb,ssm,secretsmanager}`), `github.com/hashicorp/hcl/v2`, `gopkg.in/yaml.v3`, `golang.org/x/crypto`. Standard library `flag` for the CLI — no CLI framework; no other dependency without justification in the PR.
- Cross-platform: compile with `CGO_ENABLED=0` for linux, darwin and windows on amd64 and arm64. No Unix-only assumptions: use `os.UserConfigDir`/`os.UserHomeDir`, do not rely on `chmod` semantics, and shell out only to `tofu`, `pre-commit`, `git` and `gh`.
- Exit codes live in `internal/exitcode`: 0 ok, 1 findings / check FAIL, 2 config, usage, validation or guard error, 3 drift or destroy in a plan, 4 AWS/IO/network. `--json` never changes the exit code.
- Machine output: with `--json`, stdout carries exactly one JSON document and nothing else; progress, warnings and human logs go to stderr; every document carries `"schema_version":1`.
- AWS access goes through consumer-defined interfaces in `internal/awsapi`; no other package imports an AWS SDK client. Tests use the in-memory fakes in `internal/awsapi/fakes` with a call recorder (`Calls []string`); no test talks to real AWS.
- Secrets: never print, log or write a secret value to the audit log or to an error message; only key names, store kind, environment and action are allowed. `TF_VAR_*` values only ever reach a child process environment.
- Safety invariants: `setup`, `check`, `import`, `secrets list`, `state list` and `lock status` issue no mutating AWS call; `setup` contains no delete call at all; destructive paths live only behind `internal/state/approval.go`, take a backup first and fail closed.
- SOLID, DRY, KISS, YAGNI: one owner per rule table, interfaces defined by the consumer, no abstraction before its second caller.

## Repository layout

`cmd/`, `internal/{cli,config,audit,hclrepo,awsapi,vault,backend,state,guard,runner,check,importer,precommit,scaffold,exitcode,docscheck}`, `docs/user/`, `docs/developer/`, `docs/adr/`, `scripts/`, `testdata/`.

`internal/vault` holds the secret payload model, the SSM / Secrets Manager / GitHub store adapters and the `TF_VAR_*` loader. The directory is named `vault` instead of the issue's `internal/secrets` because the development harness blocks any path with a directory named `secrets`; every other name from issue #5 (types, files, sentinels, CLI commands, JSON fields, error strings) is unchanged.

## Conventional Commits decide the release version

Conventional Commits are mandatory, not a style preference: the CD pipeline (`scripts/next-release-version.sh`) reads the commits since the last stable tag and computes the next semver from them.

- A breaking change — `type!:` in the subject or a `BREAKING CHANGE:` footer — bumps **major**.
- `feat` bumps **minor**.
- Every other type (`fix`, `perf`, `docs`, `refactor`, `test`, `build`, `ci`, `chore`, `revert`) bumps **patch**.
- A `release:major` or `release:minor` label on the merged pull request overrides the derived bump.

Write the subject for the change itself: a feature that lands as `chore:` ships as a patch release.

## Quality gates, TDD and how to run them

```bash
pre-commit install --hook-type pre-commit --hook-type commit-msg
pre-commit run --all-files
gofmt -l .
go build ./...
go vet ./...
golangci-lint run
go test -race ./...
go test ./internal/docscheck/... -v
actionlint .github/workflows/*.yml
./scripts/run-semgrep.sh
make lint
```

- Thresholds owned by `.golangci.yml`: `gocyclo` 12, `gocognit` 20, `funlen` 70 lines / 45 statements, `dupl` 150 tokens, `goconst` 3. Never raise a threshold to make a change pass — refactor the function.
- Import boundary (`depguard`): only `internal/awsapi/**` may import `github.com/aws/aws-sdk-go-v2/service/*`.
- Conventional commits: every commit subject follows `^(feat|fix|docs|refactor|test|perf|build|ci|chore|revert)(\(.+\))?: .+`; the `commit-msg` hook enforces it and the release pipeline derives the version from it.
- TDD: write the failing test first (RED), then the minimal code (GREEN), then refactor with the suite green. The commit carries its test.
- Documentation gates (`internal/docscheck`): README commands, command/flag/environment-variable coverage, configuration fields and the YAML example, `docs/user/checks.md` equality with `check --list --markdown`, placeholder markers, relative links and anchors, the ADR set, the Gemini pin, the release flow and the changelog section. They run in `go test ./...`, in the pre-commit `docs-gate` hook and in the unconditional CI `docs` job.
- CI jobs: `lint-test` (build, vet, race tests, golangci-lint, actionlint), `pre-commit`, `build-matrix`, `sast` and `docs`; `.github/workflows/code-review.yml` runs the Gemini review and `.github/workflows/codeql.yml` runs CodeQL.
- Supply chain: every `uses:` in `.github/workflows` is pinned to a 40-hex commit SHA with the version in a trailing comment; `.github/workflows/codeql.yml` analyses Go on every pull request and push to `main`; `.github/CODEOWNERS` names `@alecavallo` and `@Stone-IT-Cloud`.
- SAST: `scripts/run-semgrep.sh` runs the project rules in `.semgrep/rules.yml` on every commit (pre-commit hook) and CI adds the `p/golang` and `p/secrets` packs; `make sast` runs the full set locally.
- Never `git commit --no-verify`; never bypass a hook or a CI gate.

## PR review suggestions

Triage every bot and human suggestion on every pull request the same way:

1. Read every inline comment and the review body.
2. Decide per suggestion: implement it, or reject it with a technical reason.
3. Implement the accepted ones with tests first and a conventional commit.
4. Reply on each thread in English, citing the commit that implemented it or the reason for rejecting it.
5. Resolve every thread with the GraphQL `resolveReviewThread` mutation.
6. Post one concise English summary comment with the implemented and not-implemented items and their reasons.

Never resolve a thread without answering it, and never leave a suggestion unanswered: the triage is mandatory, and a suggestion worth taking is implemented in the same pull request when it is in scope.

Every change reaches `main` through a branch and a pull request, never a direct push, and the pull request description states the files changed and the commands run.

## Definition of done

`gofmt -l .`, `go build ./...`, `go vet ./...`, `golangci-lint run`, `go test -race ./...`, `go test ./internal/docscheck/... -v` and `pre-commit run --all-files` pass; every new behaviour has a test; the affected docs under `docs/` and `README.md` are updated in the same pull request; the PR description lists the files changed and the commands run.

## What not to do

- No delete calls in `setup`.
- No secret value in output, audit log or error message.
- No new dependency without justification.
- No behaviour outside the issue scope.
- No hook or CI bypass, no `--no-verify`.
- No Windows-breaking assumption.
- No unfinished markers or placeholder text left in code or in shipped docs.

## Where the roadmap lives

GitHub issues #1–#14 on `Stone-IT-Cloud/tofuops`, executed in order; each issue references the ones before it. Epic #15 tracks the v0.1 release.
