# AGENTS.md — working agreement for coding agents

Binding for every coding agent that touches this repository. Read it before the first edit and keep it accurate when a gate changes.

## Project in one paragraph

`tofuops` is a single Go binary that provisions and repairs an OpenTofu S3 state backend on AWS — bucket, policy, KMS keys, GitHub OIDC trust, IAM roles and an optional DynamoDB lock table — runs `tofu` behind a hard environment/tfvars guard, audits the result with a read-only catalogue and rebuilds state by importing live resources. It keeps no state of its own: every run reads live AWS plus `tofuops.yaml` and closes the gap. MIT licensed; every document is written in English.

## Documentation mandate (primary deliverable)

Documentation is a primary deliverable of this public project, not a follow-up:

- User manual: `README.md`, `docs/user/commands.md`, `configuration.md`, `checks.md`, `secrets.md`, `import.md`, `security.md`, `troubleshooting.md`.
- Developer guide: `docs/developer/architecture.md`, `testing.md`, `releasing.md`, `importer-coverage.md`, `CONTRIBUTING.md`, `docs/adr/`.

Rules:

- A behaviour change updates the affected documents in the same pull request; a PR without its documentation is incomplete.
- Every new command, flag or environment variable is documented in `docs/user/commands.md`; every config field in `docs/user/configuration.md`.
- Check IDs are documented in `docs/user/checks.md`, regenerated from `tofuops check --list --markdown`.
- Each user document opens with one paragraph stating what the reader will accomplish.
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

`cmd/`, `internal/{cli,config,audit,hclrepo,awsapi,secrets,backend,state,guard,runner,check,importer,precommit,scaffold,exitcode}`, `docs/user/`, `docs/developer/`, `docs/adr/`, `scripts/`, `testdata/`.

## Quality gates, TDD and how to run them

```bash
pre-commit install --hook-type pre-commit --hook-type commit-msg
pre-commit run --all-files
gofmt -l .
go build ./...
go vet ./...
golangci-lint run
go test -race ./...
./scripts/run-semgrep.sh
make lint
```

- Thresholds owned by `.golangci.yml`: `gocyclo` 12, `gocognit` 20, `funlen` 70 lines / 45 statements, `dupl` 150 tokens, `goconst` 3. Never raise a threshold to make a change pass — refactor the function.
- Import boundary (`depguard`): only `internal/awsapi/**` may import `github.com/aws/aws-sdk-go-v2/service/*`.
- Conventional commits: the `commit-msg` hook validates `^(feat|fix|docs|refactor|test|perf|build|ci|chore|revert)(\(.+\))?: .+`.
- TDD: write the failing test first (RED), then the minimal code (GREEN), then refactor with the suite green. The commit carries its test.
- Supply chain: every `uses:` in `.github/workflows` is pinned to a 40-hex commit SHA with the version in a trailing comment; `.github/workflows/codeql.yml` analyses Go on every pull request and push to `main`; `.github/CODEOWNERS` names `@alecavallo` and `@Stone-IT-Cloud`.
- SAST: `scripts/run-semgrep.sh` runs the project rules in `.semgrep/rules.yml` on every commit (pre-commit hook) and CI adds the `p/golang` and `p/secrets` packs; `make sast` runs the full set locally.
- Never `git commit --no-verify`; never bypass a hook or a CI gate.

## Definition of done

`go build ./...`, `go vet ./...`, `golangci-lint run`, `go test -race ./...` and `pre-commit run --all-files` pass; every new behaviour has a test; the affected docs under `docs/` and `README.md` are updated in the same pull request; the PR description lists the files changed and the commands run.

## What not to do

- No delete calls in `setup`.
- No secret value in output, audit log or error message.
- No new dependency without justification.
- No behaviour outside the issue scope.
- No hook or CI bypass, no `--no-verify`.
- No Windows-breaking assumption.
- No `TODO` or `FIXME` left in code or in shipped docs.

## Where the roadmap lives

GitHub issues #1–#14 on `Stone-IT-Cloud/tofuops`, executed in order; each issue references the ones before it. Epic #15 tracks the v0.1 release.
