# Troubleshooting

This page explains the failures you are most likely to hit while configuring secrets and running commands with them, what each message means and what to do next.

Every message is written so that no secret value appears in it: only key names, store kinds, entries, environments and actions. If you paste a message into an issue, check it against that rule first.

## cannot read the current payload for ssm: dev; re-run with --replace and the full payload to rotate without read permission

`tofuops secrets add` (or `--dry-run`) runs a merge by default, which needs to read the stored payload and your credentials answered `AccessDenied`. Nothing was written. Either:

- grant read permission (`ssm:GetParameter` plus `kms:Decrypt` for `ssm`; `secretsmanager:GetSecretValue` plus `kms:Decrypt` for `sm`) and re-run, or
- rotate as a write-only operator: pass `--replace` with the **full** payload, because replace never reads the stored one.

`secrets list` reports the same missing permission as exit code 4 with a message stating that read permission is missing.

## secrets.kind is none

`tofuops.yaml` has no `secrets.kind` (the default is `none`) or sets it to `none`, so no store is configured. Set it to `ssm`, `sm` or `github` and, for `ssm` and `sm`, set `secrets.prefix`. The command names the configuration file and the `secrets.kind` field and exits 2. See [configuration.md](configuration.md) and [secrets.md](secrets.md).

## github store: set GITHUB_TOKEN or GH_TOKEN

The `github` store needs a token to read the environment public key and write the sealed secret. Export `GITHUB_TOKEN` (or `GH_TOKEN` as a fallback) with `secrets: write` on the repository, or run the command from a workflow that provides `GITHUB_TOKEN`. Note that the token must belong to a principal that can also see the environment you name, and that in a workflow `GITHUB_TOKEN` usually cannot write repository secrets: use a token or GitHub App credential with the right scope.

## the github store cannot be read back

GitHub environment secrets are write-only: the API never returns a value, so `tofuops env exec` cannot build the child environment from them. Use `secrets.kind: ssm` or `sm` for values a command must read, and keep `github` for the GitHub Actions side of the pipeline.

## no secret payload exists at ssm /linia/tf/dev

`env exec` read an entry that does not exist yet (and `secrets list` would show `keys=`). Write the payload first:

```bash
tofuops secrets add --env dev --from-file payload.json --config tofuops.yaml
```

## unknown secret keys SENTRY_DSN

The payload contains a key that is not declared `sensitive = true` in the repository's `variables.tf`. Fix the typo, declare the variable sensitive, or pass `--allow-unknown` when the key is intentionally not read by OpenTofu. Nothing was written.

## value for SENTRY_DSN contains a newline, which is not supported by the TF_VAR export container

The payload value contains a ``\n`` or ``\r``. A `TF_VAR_*` environment variable cannot carry one. Store a single-line value (a path to a file, a base64 blob or a certificate reference) and let the consumer read the rest.

## The store refuses the write (AccessDenied)

A write failure exits 4 and keeps the AWS error, naming only the store kind and the entry. Check the write permissions of the secret operator described in [secrets.md](secrets.md#write-only-operators): `ssm:PutParameter` plus `kms:Encrypt`/`kms:GenerateDataKey` for `ssm`; `secretsmanager:PutSecretValue` and, when the secret must be created or replaced without a read, `secretsmanager:DescribeSecret` and `secretsmanager:CreateSecret`, plus `kms:Encrypt` for `sm`.
