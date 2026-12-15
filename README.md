# tofuops

Provision, verify and safely run an OpenTofu S3 state backend on AWS — single Go binary, no state of its own.

## Status

v0.1 in progress. The command surface is built task by task; `version` is available today and the rest of the commands described in the roadmap follow.

## Install

With Go 1.27 or newer:

```bash
go install github.com/Stone-IT-Cloud/tofuops/cmd/tofuops@latest
```

Every merge to `main` publishes release artifacts for linux, darwin and windows on amd64 and arm64 as `tofuops_<version>_<os>_<arch>.tar.gz` (`.zip` on Windows), together with `SHA256SUMS`:

```bash
sha256sum -c SHA256SUMS
```

## Usage

```bash
tofuops version          # tofuops <version> (commit <commit>, built <date>) — MIT License
tofuops version --json   # {"schema_version":1,"version":"...","commit":"...","date":"...","license":"MIT"}
tofuops setup --config tofuops.yaml --dry-run   # report the backend and identity actions and write nothing
tofuops check --config tofuops.yaml             # audit the backend read-only and report findings
tofuops import audit --config tofuops.yaml --repo . --json   # inventory live AWS against the HCL declarations
tofuops import generate --config tofuops.yaml --repo . --write tf/imports.tf   # render import blocks
TOFU_TFVARS_FILE=tf/envs/dev.tfvars tofuops run plan --env dev    # guard, plan and save the plan file
tofuops run apply --env dev --plan .tofuops/plans/tfplan.dev.1765000000   # verify the hash, back up and apply
tofuops --help           # list the available commands
```

## Exit codes

| Code | Meaning |
|------|---------|
| 0 | ok |
| 1 | findings / check FAIL |
| 2 | config, usage, validation or guard error |
| 3 | drift or destroy detected in a plan |
| 4 | AWS / IO / network error |

`--json` never changes the exit code, and with `--json` stdout carries exactly one JSON document.

## Documentation

- User manual: [commands](docs/user/commands.md), [configuration](docs/user/configuration.md), [checks](docs/user/checks.md), [import](docs/user/import.md), [secrets](docs/user/secrets.md), [security](docs/user/security.md), [troubleshooting](docs/user/troubleshooting.md)
- Developer guide: [architecture](docs/developer/architecture.md), [importer coverage](docs/developer/importer-coverage.md), [testing](docs/developer/testing.md), [releasing](docs/developer/releasing.md)
- Working agreement for coding agents: [AGENTS.md](AGENTS.md)

## License

MIT — see [LICENSE](LICENSE).
