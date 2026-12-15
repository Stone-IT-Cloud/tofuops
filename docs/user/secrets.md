# Secret stores

This guide shows you how to keep the `TF_VAR_*` inputs of an environment in one secret store, rotate them with or without read permission, and hand them to a command without leaking an inherited value.

Every environment has one **payload**: a single JSON object whose keys are Terraform variable names exactly as declared in `variables.tf` and whose values are strings. A key that only differs by case from a declared sensitive variable is accepted and stored under the declared name. `tofuops secrets add` writes that payload, `tofuops secrets list` prints its key names and `tofuops env exec` turns each key into a `TF_VAR_<key>` environment variable of a child process. A payload value never reaches stdout, stderr, the audit log or an error message: only key names, store kinds, entries, environments and actions are ever reported.

## Payload shape

```json
{
  "sentry_dsn": "https://public@sentry.example/1",
  "grafana_auth": "glsa_example",
  "grafana_url": "https://grafana.example"
}
```

- Every key must match `^[A-Za-z_][A-Za-z0-9_]*$` and must be a variable declared `sensitive = true` in the repository. The keys are the variable names exactly as declared in `variables.tf`; keys that only differ by case are accepted and stored under the declared name. A key that matches no declared name even case-insensitively fails the command unless you pass `--allow-unknown`, which keeps unknown keys as given.
- Every value must be a JSON string. An empty string is allowed; a value containing a newline or carriage return is rejected with `value for <key> contains a newline, which is not supported by the TF_VAR export container`, because an environment variable cannot carry it.
- A document that is not a JSON object of strings fails with `payload must be a JSON object of strings`.
- An empty object `{}` is valid: it writes an empty payload.

## The three stores

`secrets.kind` in `tofuops.yaml` selects the store; `tofuops` derives the entry name from `secrets.prefix` and the environment, and no command recomputes it.

| `secrets.kind` | Entry of `dev` | Storage | Merge | Replace | List |
|-----------------|-----------------|---------|-------|---------|------|
| `ssm` | `/<secrets.prefix>/dev` | one SSM `SecureString` parameter holding the JSON payload | reads the parameter, merges, writes back | `PutParameter` with `Overwrite` and no read | key names of the payload |
| `sm` | `<secrets.prefix>/dev` | one Secrets Manager secret holding the JSON payload | reads the value, merges, writes a new version (creates the secret when absent) | `DescribeSecret` for existence, then `PutSecretValue` or `CreateSecret`, with no value read | key names of the payload |
| `github` | `dev` | one GitHub environment secret per key | not possible: GitHub never returns a value | same as a merge: the provided keys are written | secret names only, values never readable |

`secrets.kind: none` (the default) disables the store: every secrets command exits 2 and names the configuration file and the `secrets.kind` field. See [configuration.md](configuration.md) for the schema.

A store is never read to display a value. `ssm` and `sm` read the payload to merge it and to verify a write (see below); `github` cannot read at all.

## Writing a payload

```bash
tofuops secrets add --env dev --from-file payload.json --config tofuops.yaml
cat payload.json | tofuops secrets add --env dev --stdin --config tofuops.yaml
tofuops secrets add --env dev --from-file payload.json --replace --config tofuops.yaml
tofuops secrets add --env dev --from-file payload.json --dry-run --config tofuops.yaml
```

- Exactly one of `--from-file` and `--stdin` is required; both or neither exits 2.
- `--merge` is the default and `--replace` is its opposite; passing both exits 2.
- Flow: parse the payload, validate its keys against the repository's sensitive variables, build the store, then either compute the actions (`--dry-run`) or write. `--dry-run` exits 0, prints what a merge would do and writes nothing.
- Text output names the store, the entry and the environment, then one line per key:

```
store=ssm entry=/linia/tf/dev env=dev
added sentry_dsn
unchanged grafana_url
```

When no action can be computed (a `--replace` write or the `github` store) the lines are `written <key>` instead, one per key written.

- `--json` prints exactly one document:

```json
{"schema_version":1,"env":"dev","store":"ssm","entry":"/linia/tf/dev","dry_run":false,"actions":[{"key":"sentry_dsn","action":"added"}],"written":["sentry_dsn"],"verified":true}
```

`actions` is sorted by key and each `action` is `added`, `updated` or `unchanged`. `written` lists the key names stored, sorted, and is `[]` for `--dry-run`. `verified` is `true` when the payload was read back after the write and equals what was written; it is `false` for a `--replace` write (no read) and for `github`.

### Merging and replacing

- `--merge` reads the current payload, overlays the keys you supplied and writes the union, so a key you did not mention survives. Keys you did not mention are not part of `actions`.
- `--replace` never reads the current payload: it writes exactly the payload you supplied. On AWS that is what a write-only operator can do, and it is how you rotate without read permission.
- When a merge cannot read the entry because the credentials lack permission, the command exits 2 with:

```
cannot read the current payload for ssm: dev; re-run with --replace and the full payload to rotate without read permission
```

  Nothing is written in that case. `--dry-run` performs the same read, so it fails the same way.
- An unknown key without `--allow-unknown` exits 2 naming every unknown key, stating that payload keys are the variable names as declared in `variables.tf`, and writes nothing.

## Listing key names

```bash
tofuops secrets list --env dev --config tofuops.yaml
tofuops secrets list --env dev --config tofuops.yaml --json
```

```
store=sm entry=linia/tf/dev keys=grafana_auth,grafana_url,sentry_dsn
```

```json
{"schema_version":1,"env":"dev","store":"sm","entry":"linia/tf/dev","keys":["grafana_auth","grafana_url","sentry_dsn"]}
```

`secrets list` issues no mutating call. An entry that does not exist yet has no keys and lists `keys=`. A missing read permission exits 4 with a message stating that read permission is missing.

## Running a command with the payload

```bash
tofuops env exec --env dev --config tofuops.yaml --repo . -- tofu plan
```

`env exec` loads the payload, drops **every** `TF_VAR_*` variable inherited from your shell and adds one `TF_VAR_<KEY>=<value>` per payload key to the child environment. Other variables (`PATH`, `HOME`, …) are passed through unchanged, the working directory is unchanged and stdin, stdout and stderr are inherited. The command's exit code is `tofuops`'s exit code; a spawn failure exits 4.

`--env` and `--config` are required, and the command must follow `--`. A `github` store cannot be read back, so `env exec` exits 2 with that store; use `ssm` or `sm`.

## Write-only operators

You can give an operator or a CI role permission to rotate the payload without permission to read it. The role needs only the write calls plus the KMS permissions those calls require; `GetParameter`/`GetSecretValue` and `kms:Decrypt` stay absent, or explicitly denied.

SSM (`secrets.kind: ssm`):

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": ["ssm:PutParameter"],
      "Resource": "arn:aws:ssm:us-east-1:123456789012:parameter/linia/tf/dev"
    },
    {
      "Effect": "Allow",
      "Action": ["kms:Encrypt", "kms:GenerateDataKey"],
      "Resource": "arn:aws:kms:us-east-1:123456789012:key/00000000-0000-0000-0000-000000000000"
    },
    {
      "Effect": "Deny",
      "Action": ["ssm:GetParameter", "kms:Decrypt"],
      "Resource": "*"
    }
  ]
}
```

Secrets Manager (`secrets.kind: sm`):

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": ["secretsmanager:PutSecretValue", "secretsmanager:DescribeSecret"],
      "Resource": "arn:aws:secretsmanager:us-east-1:123456789012:secret:linia/tf/dev-*"
    },
    {
      "Effect": "Allow",
      "Action": ["kms:Encrypt"],
      "Resource": "arn:aws:kms:us-east-1:123456789012:key/00000000-0000-0000-0000-000000000000"
    },
    {
      "Effect": "Deny",
      "Action": ["secretsmanager:GetSecretValue", "kms:Decrypt"],
      "Resource": "*"
    }
  ]
}
```

With those credentials, `tofuops secrets add --replace` succeeds and issues no read call, `secrets add` (merge) exits 2 with the `--replace` message above and writes nothing, and `secrets list` exits 4 stating that read permission is missing. Add `secretsmanager:CreateSecret` (and `ssm:PutParameter` with `Overwrite`, which SSM does not split) when the operator must also create an entry that does not exist yet.

## GitHub environment secrets

The `github` store writes one environment secret per payload key through the GitHub REST API. It needs a token in `GITHUB_TOKEN`, falling back to `GH_TOKEN`; without either, the command exits 2 with `github store: set GITHUB_TOKEN or GH_TOKEN`.

- The token needs `secrets: write` on the repository so it can read the environment public key and `PUT` a sealed secret.
- Every value is sealed with the environment public key (`libsodium sealed box`, `box.SealAnonymous`) before it leaves the process; the plaintext is never sent.
- `GITHUB_API_URL` overrides the API base URL (default `https://api.github.com`), which is how the tests point the store at a local `httptest` server.
- GitHub never returns a secret value, so `Read` is unsupported: there is no merge and `env exec` cannot use this store.
- The real boundary is workflow-edit permission: anyone who can edit a workflow in the repository can read every environment secret, so restrict workflow edits as tightly as the secrets themselves.

## Audit trail

`secrets add`, `secrets list` and `env exec` each append one audit record after probing the log. The record carries the command, the environment, the store kind, the entry, the key names, the actions, the result and the exit code; it never carries a payload value. See [configuration.md](configuration.md) for the record fields.
