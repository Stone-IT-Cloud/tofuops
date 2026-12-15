# Testing and local guardrails

This guide shows how to run the local gates that every commit and every pull request must pass, so you can reproduce CI on your machine before pushing.

## The gates

| Gate | Command | Notes |
|------|---------|-------|
| Format | `gofmt -l .` | Lists files that need formatting; `scripts/gofmt-check.sh` fails on them. |
| Build | `go build ./...` | |
| Vet | `go vet ./...` | |
| Lint | `golangci-lint run` | Thresholds live in `.golangci.yml`. `scripts/run-golangci-lint.sh` runs the version CI pins (v2.16.0) through `go run`. |
| Tests | `go test -race ./...` | Development is TDD: the failing test comes first, the commit carries it. |
| Documentation gates | `go test ./internal/docscheck/... -v` | Fails when a shipped document drifts from the binary; also the pre-commit `docs-gate` hook and the CI `docs` job. |
| SAST | `TOFUOPS_SEMGREP_PACKS=1 ./scripts/run-semgrep.sh` | Project rules in `.semgrep/rules.yml` plus the `p/golang` and `p/secrets` packs. |
| Workflows | `actionlint .github/workflows/*.yml` | Actionlint v1.7.12. |
| Code scanning | `.github/workflows/codeql.yml` | CodeQL (v4.39.7) analyses Go on every pull request and push to `main`, plus a weekly schedule, and reports to GitHub code scanning. |
| Shortcuts | `make build`, `make test`, `make vet`, `make lint`, `make fmt-check`, `make sast`, `make check` | |

## pre-commit

Install the two hook types once per clone:

```bash
pre-commit install --hook-type pre-commit --hook-type commit-msg
```

After that, every commit runs the hooks in `.pre-commit-config.yaml`: `go-fmt`, `go-build`, `go-vet`, `go-lint`, `go-test`, `docs-gate`, `semgrep` and, on the commit message, `commit-msg`. Run them over the whole repository at any time:

```bash
pre-commit validate-config
pre-commit run --all-files
```

`docs-gate` runs `go test ./internal/docscheck/...` whenever a Markdown file or the CLI, configuration or check catalogue changes, and `pass_filenames: false` so one stale document fails the whole document set.

Never bypass a hook with `git commit --no-verify`. Two hooks degrade gracefully instead of blocking first-time contributors: `go-lint` skips with a message when no Go toolchain is available, and `semgrep` skips with a message when the `semgrep` binary is missing. CI always installs both and never skips.

## CI pipeline

`.github/workflows/ci.yml` gives every gate exactly one owner, so a pull request never pays for the same check twice:

| Job | What it runs |
|-----|--------------|
| `lint-test` | `go build ./...`, `go vet ./...`, `go test -race -coverprofile=coverage.out ./...` (every Go test), golangci-lint at the pinned version, actionlint over `.github/workflows`, and the coverage artifact. |
| `pre-commit` | `pre-commit validate-config` and `pre-commit run --all-files` for the hooks CI does not run elsewhere, with `SKIP=go-fmt,go-build,go-vet,go-lint,go-test,docs-gate,semgrep`. No Go toolchain is installed in this job. |
| `build-matrix` | The six cross-compiles (linux/darwin/windows × amd64/arm64) with `CGO_ENABLED=0`. |
| `sast` | semgrep with `.semgrep/rules.yml` plus the registry packs for Go and leaked secrets. |
| `docs` | `go test ./internal/docscheck/... -v`, unconditionally on every pull request and push: the job has no `if` guard and owns the documentation gates. |

The CI jobs are `lint-test`, `pre-commit`, `build-matrix`, `sast` and `docs`; `actionlint` runs inside `lint-test`, so there is no separate `workflow-lint` job. `.github/workflows/code-review.yml` adds the Gemini review job and `.github/workflows/codeql.yml` adds the CodeQL analysis.

Caching keeps a run short: `setup-go` restores the module and build caches for `lint-test`, `codeql` and `release` (the `build-matrix` jobs set `cache: false`, because a job that downloads nothing would otherwise win the shared cache key with an empty archive and force every later run to download everything again), and an explicit `actions/cache` entry stores the `golangci-lint` and `actionlint` binaries keyed by the runner OS, the `go.mod` hash, the pinned tool versions and their resolved Go toolchain, so golangci-lint's module graph is compiled once per version instead of on every run. A step after the restore or install verifies that each restored binary reports the expected version before the gates use it.

`.github/workflows/codeql.yml` adds the CodeQL analysis on its own workflow, because code scanning needs the `security-events: write` permission that the pull request pipeline does not grant.

## Documentation gates and actionlint

`internal/docscheck` runs in `go test ./...`, in the CI `docs` job and in the pre-commit `docs-gate` hook. Run it alone with:

```bash
go test ./internal/docscheck/... -v
```

The package fails when a fenced `tofuops` command of `README.md` names an unknown command or flag, when `docs/user/commands.md` misses a subcommand, flag or environment variable, when `docs/user/configuration.md` misses a configuration field or its YAML example does not load with `config.LoadBytes`, when `docs/user/checks.md` differs from `tofuops check --list --markdown`, when a shipped document carries a placeholder marker or a broken relative link or anchor, when `README.md` fails to link a page under `docs/user/` or `docs/developer/`, when `docs/user/github-action.md` drops a required part of the action contract, when `action.yml` is not valid YAML, when an ADR is missing or malformed, when the Gemini pin of the workflow is not stated in `docs/developer/testing.md`, when `docs/developer/releasing.md` drifts from the release flow or when `CHANGELOG.md` loses its `Unreleased` section. Each drift test is verified by a temp-fixture test that mutates the document and asserts the failure.

Workflow syntax is checked with actionlint v1.7.12, installed locally with:

```bash
go install github.com/rhysd/actionlint/cmd/actionlint@v1.7.12
actionlint .github/workflows/*.yml
```

## AWS fakes and the call recorder

No test talks to real AWS. `internal/awsapi/fakes` implements every port in memory and records what was asked of it, so a test can assert both behaviour and the safety invariants (for example that `setup` issues no delete call).

```go
bucket := &fakes.FakeBucket{}
bucket.SeedBucket("tofuops-tfstate-123456789012", "us-east-1")
bucket.SeedVersioning("tofuops-tfstate-123456789012", awsapi.VersioningEnabled)

if err := bucket.PutBucketPolicy(ctx, "tofuops-tfstate-123456789012", document); err != nil {
    t.Fatal(err)
}
if !slices.Contains(bucket.MutatingCalls(), "PutBucketPolicy tofuops-tfstate-123456789012") {
    t.Error("the policy write was not recorded")
}
```

- Every port method records exactly one entry formatted as `"<Method> <compact target>"`. `Calls` keeps the full history; `MutatingCalls()` keeps the methods whose name starts with `Put`, `Create`, `Delete`, `Attach`, `Enable`, `Update`, `Tag` or `Schedule`, and `ReadCalls()` keeps the rest. `Reset()` clears the recorder and the injected errors.
- Seeding helpers (`SeedBucket`, `SeedVersioning`, `SeedPolicy`, `SeedObject`, `SeedRole`, `SeedKey`, `SeedAlias`, `SeedParameter`, `SeedSecret`, `SeedTable`, `SeedIdentity`, …) pre-populate state so a test starts from a realistic account without scripting the setup calls.
- `SetError(method, err)` makes one method fail with the error you choose (`nil` clears it); the injected error passes through the translation contract, so `errors.Is(err, awsapi.ErrAccessDenied)` works the same way it does with the real adapters.
- Defaults mimic AWS closely enough for tests: an unset bucket policy or missing object returns `ErrNotFound`, creating an existing bucket returns `ErrAlreadyExists`, deleting a non-empty bucket returns `ErrConflict`, and versioning starts as the empty status.

## Tests and fakes

- Tests never talk to real AWS. The in-memory fakes in `internal/awsapi/fakes` (issue #4 of the v0.1 epic) record every call in `Calls []string`, so a test can assert that `setup`, `check`, `import`, `secrets list`, `state list` and `lock status` issue no mutating AWS call.
- No test executes the real `tofu` binary. `internal/runner.Exec` is the process boundary; the runner tests inject a fake that records `(name, args, env, dir)` and answers each command, and the CLI tests replace the `newExec` seam with the same kind of fake, which writes the plan file for `-out=` and returns a `show -json` fixture. The guard tests prove that a refused invocation leaves the fake with zero calls.
- The `internal/vault` store adapters are tested over `FakeSSM` and `FakeSecretsManager` — Entry names, absent entries, merge preserving untouched keys, zero `GetParameter`/`GetSecretValue` calls on replace, read denied mapped to `ErrReadForbidden` and write denied keeping `awsapi.ErrAccessDenied`. The GitHub adapter runs against a local `net/http/httptest` server with `GITHUB_API_URL` pointed at it, generates a real NaCl keypair and unseals every `encrypted_value` back with `box.OpenAnonymous`, so the sealing round trip is proven and the test never touches the network. The CLI tests in `internal/cli` replace the AWS client seam with the fakes and run each command through `cli.Run`, asserting the text and JSON contracts and that a sentinel value never appears in stdout, stderr or the audit log.
- `internal/workflows` keeps the guardrails honest: it parses the workflow files, `.goreleaser.yaml`, `.golangci.yml`, `.pre-commit-config.yaml` and the composite `action.yml`, and runs the repository scripts, so a loosened threshold, an unpinned action or a composite step that passes `-auto-approve` fails a test instead of passing review.
- `internal/docscheck` keeps the shipped documents honest: it compares `README.md`, `docs/user/*`, `docs/developer/*`, `docs/adr/*`, `CONTRIBUTING.md`, `SECURITY.md`, `CHANGELOG.md` and `AGENTS.md` against the CLI registry, the configuration schema, the check catalogue renderer and the workflow pin, and every drift check has a temp-fixture test proving a stale document fails.
- Tests run on Linux in CI. Windows and macOS are compile-only in the build matrix, so tests that need a shell script skip on Windows.
- `TOFUOPS_INTEGRATION=1` may enable an integration suite in later issues; it never runs in CI.

## Gemini code review

`.github/workflows/code-review.yml` comments a Gemini review on every pull request of this repository. The action is pinned by commit SHA with the tag in a trailing comment:

```yaml
uses: Stone-IT-Cloud/gemini-code-review-action@367db566763cdbd187af5f81443c524b85740ac2 # v1.8.2
```

Version v1.8.2 fixes the unparseable reviews seen before it: the action now ignores the model's thinking parts, floors the output budget at 32768 tokens and retries a model that answers without a readable verdict.

The SHA pin is deliberate: a tag can be moved, a commit cannot, so the review that runs on a pull request is exactly the code that was reviewed when the pin was written. Bump the pin and its `# vX.Y.Z` comment together, and update the repository secret `GEMINI_API_KEY` when the action needs it. Fork pull requests receive no repository secrets, so the job is skipped there. The model comes from `GEMINI_MODEL` (`gemini-3.8-flash`). The diff is built from the base and head commits of the event (`git diff "$BASE_SHA...$HEAD_SHA"`), so a push that lands while the job runs cannot change what the reviewer reads.
