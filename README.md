# tofuops

Provision, verify and safely run an OpenTofu S3 state backend on AWS — one Go binary that closes the gap between `tofuops.yaml` and live AWS, so you can set up a remote state backend, audit it, run guarded plans and rebuild a lost state without a second tool.

## What it is and what it is not

`tofuops` is a single Go binary that provisions and repairs an OpenTofu S3 state backend on AWS — the bucket and its policy, encryption, versioning, lifecycle and public access block, one KMS key per environment, the GitHub OIDC provider, the plan and deploy IAM roles and an optional DynamoDB lock table — audits the result with a read-only check catalogue, runs `tofu plan` and `tofu apply` behind a hard environment and tfvars guard, stores per-environment secret payloads in SSM, Secrets Manager or GitHub and rebuilds state by importing live resources.

It is **not** a tool that keeps state of its own: no database, no hidden manifest and no lockfile. Every run reads live AWS plus `tofuops.yaml`, compares them, closes the gap and exits with a code that tells automation what happened. It does not replace OpenTofu, and it does not install `tofu`.

## Status

v0.1 is feature complete: every command of the roadmap exists, the documentation set under `docs/` is enforced by the drift tests of `internal/docscheck`, and every merge to `main` publishes a release.

## Install

### Released binaries

Every merge to `main` publishes builds for linux, darwin and windows on amd64 and arm64 as `tofuops_<version>_<os>_<arch>.tar.gz` (`.zip` on Windows), together with `SHA256SUMS`, on [GitHub Releases](https://github.com/Stone-IT-Cloud/tofuops/releases):

```bash
curl -LO https://github.com/Stone-IT-Cloud/tofuops/releases/latest/download/tofuops_0.1.0_linux_amd64.tar.gz
curl -LO https://github.com/Stone-IT-Cloud/tofuops/releases/latest/download/SHA256SUMS
sha256sum -c SHA256SUMS --ignore-missing
tar -xzf tofuops_0.1.0_linux_amd64.tar.gz
./tofuops version
```

### From source

With Go 1.27 or newer:

```bash
go install github.com/Stone-IT-Cloud/tofuops/cmd/tofuops@latest
```

## Quickstart

Five commands take a project from `tofuops.yaml` to an applied plan and a visible state history:

```bash
tofuops setup --config tofuops.yaml                    # create or repair the backend and identity
tofuops check --config tofuops.yaml --repo .           # audit live AWS and the repository, read-only
TOFU_TFVARS_FILE=tf/envs/dev.tfvars tofuops run plan --env dev --config tofuops.yaml
tofuops run apply --env dev --config tofuops.yaml --plan .tofuops/plans/tfplan.dev.1765000000
tofuops state list --config tofuops.yaml --env dev
```

## Commands

| Command | What it does |
|---------|--------------|
| `tofuops version` | Print the version, commit and build date, or one JSON document with `--json`. |
| `tofuops setup` | Create or repair the bucket, KMS keys, OIDC provider, IAM roles and optional DynamoDB lock table, with a dry run. |
| `tofuops check` | Run the read-only check catalogue against AWS, the repository and the secret store; `--list --markdown` prints the catalogue and `--drift` reports live drift per environment without writing a plan file. |
| `tofuops run plan` | Guard the environment and tfvars file, run `tofu plan`, save the plan and exit 3 on a destructive plan. |
| `tofuops run apply` | Verify the plan hash, apply the saved plan after a backup and the destroy gate. |
| `tofuops state backup`, `state list`, `state restore` | Back up, list and restore state versions; restore takes a backup first and needs typed confirmation. |
| `tofuops lock status`, `lock release` | Inspect the S3 lock object and release a stale lock behind the approval gate. |
| `tofuops secrets add`, `secrets list` | Write and list the per-environment secret payload names in SSM, Secrets Manager or GitHub. |
| `tofuops env scaffold`, `env exec` | Generate an env tfvars skeleton and run a child command with the `TF_VAR_*` environment of a payload. |
| `tofuops import audit`, `tofuops import generate` | Inventory live AWS against the HCL declarations and render import blocks without guessing. |
| `tofuops precommit install`, `precommit template` | Write or compare the shared `.pre-commit-config.yaml` template and install its git hooks. |
| `tofuops teardown` | Back up every state version, then delete the versions and the bucket behind the approval gate. |

## Exit codes

| Code | Meaning |
|------|---------|
| 0 | ok |
| 1 | findings / check FAIL |
| 2 | config, usage, validation or guard error |
| 3 | drift or destroy detected in a plan |
| 4 | AWS / IO / network error |

`--json` never changes the exit code, and with `--json` stdout carries exactly one JSON document with `"schema_version": 1`; progress, warnings and human logs go to stderr.

## Documentation

- User manual: [commands](docs/user/commands.md), [configuration](docs/user/configuration.md), [checks](docs/user/checks.md), [secrets](docs/user/secrets.md), [import](docs/user/import.md), [GitHub Action](docs/user/github-action.md), [security](docs/user/security.md), [troubleshooting](docs/user/troubleshooting.md)
- Developer guide: [architecture](docs/developer/architecture.md), [testing](docs/developer/testing.md), [releasing](docs/developer/releasing.md), [importer coverage](docs/developer/importer-coverage.md)
- Decision records: [docs/adr/README.md](docs/adr/README.md)
- Contributing: [CONTRIBUTING.md](CONTRIBUTING.md)
- Security policy: [SECURITY.md](SECURITY.md)
- Changelog: [CHANGELOG.md](CHANGELOG.md)
- Working agreement for coding agents: [AGENTS.md](AGENTS.md)

## License

MIT — see [LICENSE](LICENSE).
