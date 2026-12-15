# GitHub Action

This guide shows you how to run `tofuops check`, a guarded `tofuops run plan` and an optional `tofuops run apply` from a GitHub Actions workflow with the published `tofuops` composite action, so every repository runs the same guarded pipeline instead of a hand-copied block of YAML.

## What the action does

The action lives at the root of this repository (`action.yml`) and is published with every release. A run performs these steps in order:

1. downloads the `tofuops` release artifact for the runner operating system and architecture, verifies it against the release `SHA256SUMS` and installs the binary;
2. downloads OpenTofu at `tofu-version`, verifies it against the OpenTofu checksum file and installs `tofu`;
3. runs `tofuops check --json --env <env> --config <config> --repo <repo>`, adding `--drift` when `drift` is `"true"`, and exposes the JSON document as `check-report`;
4. unless `mode` is `check`, runs `tofuops run plan --json` and exposes the saved plan as `plan-file` and its digest as `plan-sha256`;
5. when `mode` is `plan-apply`, runs `tofuops run apply --plan <file>` against the plan the same job just created.

The action never passes `-auto-approve` to `tofu`, never accepts an AWS credential input and never handles secret values: the caller configures AWS credentials through OIDC before the action runs, and the secret loader inside `tofuops` reads the configured store with the assumed role. With `apply-on-destroy: true` the action passes `--expect-destroy`, `--confirm <env>` and `TOFUOPS_ALLOW_DESTROY=1` to `run apply`, so a plan that destroys or replaces resources is applied only when the caller opted in and the environment approved the job.

## Caller workflow

The caller grants the job an OIDC token and read-only repository access, assumes the role with `aws-actions/configure-aws-credentials`, and passes the dispatch inputs to the action:

```yaml
name: OpenTofu

on:
  workflow_dispatch:
    inputs:
      env:
        description: Environment from tofuops.yaml
        required: true
        default: dev
      mode:
        description: check, plan or plan-apply
        required: true
        default: plan
        type: choice
        options: [check, plan, plan-apply]
      apply-on-destroy:
        description: Allow plan-apply to apply a destructive plan
        required: false
        default: "false"
        type: choice
        options: ["false", "true"]

permissions:
  id-token: write
  contents: read

jobs:
  tofuops:
    runs-on: ubuntu-latest
    # The prod environment carries the required reviewers, so a job that targets
    # prod waits for their approval before it assumes a role or runs tofu.
    environment: ${{ inputs.env }}
    steps:
      - uses: actions/checkout@v4
      - uses: aws-actions/configure-aws-credentials@v4
        with:
          role-to-assume: ${{ vars.TOFUOPS_ROLE_ARN }}
          aws-region: ${{ vars.AWS_REGION }}
      - id: tofuops
        uses: Stone-IT-Cloud/tofuops@v1
        env:
          TOFU_TFVARS_FILE: tf/envs/${{ inputs.env }}.tfvars
        with:
          env: ${{ inputs.env }}
          config: tofuops.yaml
          repo: .
          mode: ${{ inputs.mode }}
          apply-on-destroy: ${{ inputs.apply-on-destroy }}
          extra-vars: |
            image_tag=${{ github.sha }}
      - uses: actions/upload-artifact@v4
        if: always()
        with:
          name: tofuops-check
          path: ${{ steps.tofuops.outputs.check-report }}
```

`TOFU_TFVARS_FILE` is mandatory for `run plan`, `run apply` and `check --drift` with `--env` and is never defaulted by the action; set it in the job or the step environment as above.

The role handed to `configure-aws-credentials` follows the mode. `tofuops setup` provisions a read-only plan role `<project>-tofu-plan`, trusted for any branch of the repository, and one deploy role `<project>-tofu-deploy-<env>` per environment, trusted only for the GitHub environment with that exact name. Use the plan role for `check` and `plan`, and the deploy role of the environment for `plan-apply`. Because the deploy role trusts `repo:<org>/<repo>:environment:<env>`, the job must declare `environment: <env>` so the OIDC subject matches; the [security guide](security.md#identity-trust-policies-kms-keys-and-roles) lists both trust policies and their least-privilege permissions.

The `plan` artifact is local to the runner that produced it: the saved plan file, the audit log that binds its SHA-256 (or the digest sidecar when `TOFUOPS_AUDIT_LOG=-`) and the backup all live on that filesystem. Keep `plan` and the `apply` in the **same job**, as the `plan-apply` mode does; do not upload the plan to a second job and apply it there.

### Protecting production

Create the `prod` environment in the repository settings and add **required reviewers** to it. A job with `environment: prod` then waits for an approval before it starts, so the OIDC token for the deploy role, the plan and the apply stay behind human review. Combine that with `apply-on-destroy`:

- `mode: plan-apply` with `apply-on-destroy: "false"` refuses a destructive plan and exits 3; nothing is applied.
- `mode: plan-apply` with `apply-on-destroy: "true"` passes `--expect-destroy --confirm <env>` and sets `TOFUOPS_ALLOW_DESTROY=1`, so the destructive apply proceeds only after the environment reviewers approved the run. The [commands reference](commands.md#run-apply) states the full destroy gate and approval contract.

## Scheduled drift report

Schedule the published action in `mode: check` with `drift: "true"` to report live drift on a cron schedule without applying anything. The scheduled job needs no repository write permission: only `id-token: write` for the OIDC role assumption and `contents: read` for checkout, with the read-only plan role. The action runs `tofuops check --json --env <env> --config <config> --repo <repo> --drift`, never writes a plan file and exits 3 when the environment drifted, so the workflow run flags the drift.

```yaml
name: OpenTofu drift report

on:
  schedule:
    - cron: "0 6 * * *"
  workflow_dispatch:

permissions:
  id-token: write
  contents: read

jobs:
  drift:
    runs-on: ubuntu-latest
    strategy:
      matrix:
        env: [dev, prod]
    steps:
      - uses: actions/checkout@v4
      - uses: aws-actions/configure-aws-credentials@v4
        with:
          role-to-assume: ${{ vars.TOFUOPS_PLAN_ROLE_ARN }}
          aws-region: ${{ vars.AWS_REGION }}
      - id: tofuops
        uses: Stone-IT-Cloud/tofuops@v1
        env:
          TOFU_TFVARS_FILE: tf/envs/${{ matrix.env }}.tfvars
        with:
          env: ${{ matrix.env }}
          config: tofuops.yaml
          repo: .
          mode: check
          drift: "true"
      - uses: actions/upload-artifact@v4
        if: always()
        with:
          name: tofuops-check-${{ matrix.env }}
          path: ${{ steps.tofuops.outputs.check-report }}
```

The scheduled job uses only the read-only plan role `<project>-tofu-plan`; the [commands manual](commands.md#drift-report) documents the `--drift` flags, the JSON array shape and the exit codes.

## Inputs

| Input | Required | Default | Description |
|-------|----------|---------|-------------|
| `env` | yes | — | Environment name from `tofuops.yaml`, passed to `check`, `run plan` and `run apply`. |
| `config` | no | `tofuops.yaml` | Path to the `tofuops.yaml` configuration file. |
| `repo` | no | `.` | Path to the OpenTofu repository. |
| `tofu-version` | no | `1.13.0` | OpenTofu version to install; the default matches the `repo.min_tofu_version` default in [configuration.md](configuration.md). |
| `mode` | no | `plan` | `check` runs only the audit, `plan` audits and saves a plan, `plan-apply` audits, plans and applies the saved plan in the same job. |
| `apply-on-destroy` | no | `false` | `true` allows `plan-apply` to apply a plan that destroys or replaces resources. |
| `extra-vars` | no | empty | Newline-separated `KEY=VALUE` pairs forwarded to `tofuops run plan` as repeated `--extra-var KEY=VALUE` flags, one `TF_VAR_<KEY>` per pair in the `tofu` child environment. |
| `drift` | no | `false` | `true` makes the check step run `tofuops check --drift` and report live drift read-only, exiting 3 when the environment drifted. |

## Outputs

| Output | Description |
|--------|-------------|
| `check-report` | Path of the JSON document printed by `tofuops check --json`, for example to upload it as an artifact. |
| `plan-file` | Path of the saved plan file produced by `tofuops run plan`; empty in `check` mode. |
| `plan-sha256` | SHA-256 digest of the saved plan file reported by `tofuops run plan`; empty in `check` mode. |

## Behaviour and exit codes

The action propagates the exit code of the command that failed: `0` on success, `1` when `check` reports a `FAIL` finding, `2` on a configuration, usage or guard error, `3` when a plan destroys or replaces resources and is not applied or when `drift: "true"` finds drift, `4` on an AWS, IO or network error. The [commands reference](commands.md#exit-codes) documents the codes.

- A non-zero `check` stops the run before the plan; the JSON report is still written and exposed as `check-report`. With `drift: "true"` that report is the array of drift blocks and exit `3` means at least one environment drifted.
- `run plan` exits `3` on a destructive plan. In `plan` mode the action ends with exit `3`; in `plan-apply` mode it ends with exit `3` unless `apply-on-destroy` is `true`, in which case the apply step runs.
- The apply step runs only in `plan-apply` mode, only against the saved plan of the same job, and never re-plans. It never passes `-auto-approve` and applies only the plan file with `tofu apply -input=false <plan>` behind the guard.

The runner needs `bash`, `git`, `curl`, `tar`, `unzip` and `jq`; GitHub-hosted runners provide all of them. The [commands manual](commands.md) is the reference for every `tofuops` command, flag and exit code, and the [configuration guide](configuration.md) documents `tofuops.yaml`.

## Versioning

The release pipeline publishes a moving major tag next to every release tag: `v1` points at the latest `v1.x.y`, and `v0` points at the latest `v0.x.y`. Pin the action to the major tag (`Stone-IT-Cloud/tofuops@v1`) to follow the newest release of that major, or to a full commit SHA for an immutable pin. The [release guide](../developer/releasing.md) explains how the tags are published.
