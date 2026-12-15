# Rebuilding state with `import`

This manual explains how to rebuild an OpenTofu state from live AWS after the managed backend was lost: `tofuops import audit` inventories what exists and how sure the match is, `tofuops import generate` turns it into `import` blocks, and the agent or operator drives the rest with `tofu plan` and `tofuops run plan`. Neither command writes to AWS, to the state bucket or to disk unless you pass `--write`, so the inventory is safe to run at any time.

## The agent workflow

```bash
# 1. inventory: one JSON document, deterministic, read-only
tofuops import audit --config tofuops.yaml --repo . --json > audit.json

# 2. render the import blocks next to the configuration
tofuops import generate --config tofuops.yaml --repo . --write tf/imports.tf

# 3. read the result: only unique matches are uncommented
less tf/imports.tf

# 4. review every candidate marked REVIEW before uncommenting it
# 5. let OpenTofu plan against the imported state
TOFU_TFVARS_FILE=tf/envs/dev.tfvars tofuops run plan --env dev

# 6. the plan must report no changes; anything else is drift to reconcile first
```

The loop is the same for a human and for an agent:

1. `import audit --json` lists every matched resource with the evidence that produced the match. Anything ambiguous is `match: "candidate"` with `needs_review: true` — never import a candidate without checking the evidence.
2. `import generate` emits one `import { to = … id = "…" }` block per `resources[]` entry, sorted by address, and comments out the entries that need review behind `# REVIEW: <address> (candidate match needs review)`.
3. Only after the audit reports no remaining `needs_review`, `unmapped` or `missing` entries, run `tofuops run plan`. A plan with no changes proves the import ids were right.
4. Remove the generated import file from the configuration once the state carries the resources, so later plans do not re-import them.

`import generate` never uses the `identity` attribute: OpenTofu up to 1.13 only supports `import { … id = "…" }`, and the audit always prints the id in that form.

## `import audit`

```bash
tofuops import audit --config tofuops.yaml --repo <path> [--env <env>] [--json]
```

Flags:

- `--config <path>` — path to `tofuops.yaml`; defaults to `<repo>/tofuops.yaml` when `--repo` is set, else `tofuops.yaml` in the working directory.
- `--repo <path>` — path to the OpenTofu repository; defaults to the current directory.
- `--env <name>` — limit the state check to this environment; without it the state object of every configured environment is read.
- `--json` — emit one JSON document instead of text.

Exit codes: 0 when every declared supported type was discovered without error; 2 on a configuration or repository error; 4 when a discovery call failed, while the document is still printed with `partial: true`.

Discovery runs only for resource types the repository declares: a repository with no `aws_route53_record` never calls Route 53. The state read never writes: the state object of each environment is read with `GetObject` and a missing object simply means the state is empty.

## `import generate`

```bash
tofuops import generate --config tofuops.yaml --repo <path> [--write <file>] [--force] [--json]
```

Flags:

- `--config <path>` — path to `tofuops.yaml`; defaults to `<repo>/tofuops.yaml` when `--repo` is set, else `tofuops.yaml` in the working directory.
- `--repo <path>` — path to the OpenTofu repository; defaults to the current directory.
- `--write <file>` — write the blocks to this file instead of stdout; refuses to overwrite an existing file without `--force`.
- `--force` — allow `--write` to overwrite an existing file.
- `--json` — emit one JSON document instead of the HCL.

Exit codes: 0 on success; 2 when `--write` names an existing file without `--force`, or on a configuration error; 4 when a discovery call failed (the JSON document still reports the blocks it rendered).

Text output is the HCL document, so `tofuops import generate > tf/imports.tf` works. Under `--json` the document is:

```json
{"schema_version":1,"blocks":10,"review_blocks":1,"written_path":"tf/imports.tf","dry_run":false}
```

`blocks` counts every rendered import block, `review_blocks` how many of them are commented out; `dry_run` is `true` and `written_path` empty when no `--write` was given. With `--write` and `--json` the written path is also reported on stderr.

## The audit document

```json
{
  "schema_version": 1,
  "project": "linia",
  "account": "454334563305",
  "region": "us-east-1",
  "partial": false,
  "errors": [],
  "resources": [
    {
      "address": "aws_s3_bucket.site",
      "resource_type": "aws_s3_bucket",
      "import_id": "www.example.com",
      "match": "unique",
      "confidence": "high",
      "evidence": ["bucket=www.example.com"],
      "needs_review": false
    }
  ],
  "already_in_state": [],
  "unmapped": [],
  "missing": [],
  "unsupported_types": [],
  "not_importable": [],
  "next_actions": [],
  "summary": {"targets": 12, "matched": 10, "needs_review": 1, "unmapped": 1, "missing": 0}
}
```

| Field | Meaning |
|-------|---------|
| `schema_version` | Always `1`. |
| `project`, `account`, `region` | From `tofuops.yaml`. |
| `partial` | `true` when at least one discovery call failed; the process then exits 4. |
| `errors[]` | One entry per failed call: `{service, action, message}`, sorted by service, action and message. |
| `resources[]` | Matched pairs, sorted by `address` then `import_id`: `address` (HCL address, indexed for `count`/`for_each`), `resource_type`, `import_id`, `match`, `confidence`, `evidence[]`, `needs_review`. |
| `already_in_state[]` | Matched targets the state object already tracks: `{address, type, identity}`; they are excluded from `resources[]`. |
| `unmapped[]` | Live resources no declaration matches: `{type, identity, name, evidence, reason}`. They never appear in `resources[]` as a guessed address. |
| `missing[]` | Declared targets with no live resource: `{address, type, reason}` where the reason is `declared in HCL, not found live`. |
| `unsupported_types[]` | Declared types without a discovery adapter: `{provider, type, live_count}`; `live_count` is `-1` because no adapter can count them. |
| `not_importable[]` | Declared types that never have an import id: `{type, address, action, reason}` with `action` `freeze` or `skip`. |
| `next_actions[]` | What to do next, ordered by impact: needs review, then unmapped, then unsupported types, then non-importable declarations. |
| `summary` | `{targets, matched, needs_review, unmapped, missing}`; `targets` counts the importable instances declared in HCL and `matched` the `resources[]` entries that do not need review. |

Every array is sorted (`resources` by `address` then `import_id`, the others by their primary field) and always present, so two runs against the same AWS state produce byte-identical JSON.

## Confidence and `needs_review`

The matcher never guesses. A target matches a live resource only when the type is the same and one of these holds:

- **Identity attribute equality** — the joined literal HCL attributes of the declaration equal the live identity. When that key is the import id itself, `confidence` is `high`; when the declaration names the resource instead of its id (for example the name of an IAM policy or a topic), `confidence` is `medium`.
- **Tag evidence** — the declaration carries no usable identity, and the live resource carries the tag `Name` equal to the declared name or the resource label. `confidence` is `medium` and the evidence reads `tag Name=<value>`.

One target matched by one live resource is `match: "unique"` with `needs_review: false`. As soon as a target matches more than one live resource, or a live resource matches more than one target, every pair becomes `match: "candidate"` with `confidence: "low"`, `needs_review: true` and an extra `candidates=<sorted addresses>` evidence entry. `import generate` comments those blocks out until a human resolves them.

`evidence[]` records how the match was found (`bucket=www.example.com`, `role=tofuops-plan`, `tag Name=site`, `candidates=…`), so a reviewer can verify it without reading the code.

## Unsupported and non-importable declarations

- **Unsupported** — any declared type without a discovery adapter (an `aws_*` type outside the table below, or any non-AWS provider such as `grafana_dashboard`) lands in `unsupported_types[]` with its provider prefix, and `next_actions[]` states that it must be imported manually. It is never silently dropped.
- **Freeze** — `random_id` and `random_password` have generated values with no live AWS resource. They are listed in `not_importable[]` with `action: "freeze"`: keep them in HCL, restore their state values from a backup or regenerate them, and never import them.
- **Skip** — `terraform_data`, `time_sleep` and `aws_acm_certificate_validation` are local bookkeeping resources with no import id. They are listed with `action: "skip"`.

## Supported types

Every type below has a read-only discovery adapter over `internal/awsapi` and the documented import id. The same table lives in code in `internal/importer/ids.go`, and [../developer/importer-coverage.md](../developer/importer-coverage.md) maps each type to its discovery call and its coverage test.

| Type | Discovery calls | Import id |
|------|-----------------|-----------|
| `aws_s3_bucket` | `ListBuckets, GetBucketTags` | bucket name |
| `aws_s3_bucket_public_access_block` | `ListBuckets, GetPublicAccessBlock` | bucket name |
| `aws_s3_bucket_policy` | `ListBuckets, GetBucketPolicy` | bucket name |
| `aws_s3_bucket_versioning` | `ListBuckets, GetBucketVersioning` | bucket name |
| `aws_s3_bucket_server_side_encryption_configuration` | `ListBuckets, GetBucketEncryption` | bucket name |
| `aws_s3_bucket_lifecycle_configuration` | `ListBuckets, GetLifecycleConfiguration` | bucket name |
| `aws_s3_bucket_logging` | `ListBuckets, GetBucketLogging` | bucket name |
| `aws_s3_bucket_ownership_controls` | `ListBuckets, GetBucketOwnershipControls` | bucket name |
| `aws_s3_bucket_acl` | `ListBuckets, GetBucketAcl` | bucket name |
| `aws_s3_bucket_website_configuration` | `ListBuckets, GetBucketWebsite` | bucket name |
| `aws_s3_bucket_cors_configuration` | `ListBuckets, GetBucketCors` | bucket name |
| `aws_s3_bucket_object_lock_configuration` | `ListBuckets, GetObjectLockConfiguration` | bucket name |
| `aws_s3_bucket_replication_configuration` | `ListBuckets, GetBucketReplication` | bucket name |
| `aws_route53_zone` | `ListHostedZones` | zone id without /hostedzone/ |
| `aws_route53_record` | `ListHostedZones, ListResourceRecordSets` | <zone_id>_<name>_<type>[_<set_identifier>] |
| `aws_acm_certificate` | `ListCertificates (us-east-1 and the configured region)` | certificate ARN |
| `aws_cloudfront_distribution` | `ListDistributions` | distribution id |
| `aws_cloudfront_function` | `ListFunctions` | function name |
| `aws_cloudfront_origin_access_identity` | `ListCloudFrontOriginAccessIdentities` | origin access identity id |
| `aws_cloudfront_origin_access_control` | `ListOriginAccessControls` | origin access control id |
| `aws_cloudfront_cache_policy` | `ListCachePolicies` | cache policy id |
| `aws_kms_key` | `ListKeys, DescribeKey` | key id |
| `aws_kms_alias` | `ListAliases` | alias name |
| `aws_kms_key_policy` | `ListKeys, GetKeyPolicy` | key id |
| `aws_cloudwatch_log_group` | `DescribeLogGroups` | log group name |
| `aws_cloudwatch_metric_alarm` | `DescribeAlarms` | alarm name |
| `aws_cloudwatch_log_metric_filter` | `DescribeLogGroups, DescribeMetricFilters` | <log_group>:<filter_name> |
| `aws_cloudwatch_log_resource_policy` | `DescribeResourcePolicies` | policy name |
| `aws_iam_role` | `ListRoles` | role name |
| `aws_iam_policy` | `ListPolicies (scope Local)` | policy ARN |
| `aws_iam_role_policy` | `ListRoles, ListRolePolicies, GetRolePolicy` | <role_name>:<policy_name> |
| `aws_iam_role_policy_attachment` | `ListRoles, ListAttachedRolePolicies` | <role_name>/<policy_arn> |
| `aws_iam_instance_profile` | `ListInstanceProfiles` | instance profile name |
| `aws_iam_openid_connect_provider` | `ListOpenIDConnectProviders, GetOpenIDConnectProvider` | provider ARN |
| `aws_lambda_function` | `ListFunctions` | function name |
| `aws_lambda_permission` | `ListFunctions, GetPolicy` | <function_name>/<statement_id> |
| `aws_lambda_event_source_mapping` | `ListEventSourceMappings` | mapping UUID |
| `aws_apigatewayv2_api` | `GetApis` | API id |
| `aws_apigatewayv2_stage` | `GetApis, GetStages` | <api_id>/<stage_name> |
| `aws_apigatewayv2_route` | `GetApis, GetRoutes` | <api_id>/<route_id> |
| `aws_apigatewayv2_integration` | `GetApis, GetIntegrations` | <api_id>/<integration_id> |
| `aws_apigatewayv2_authorizer` | `GetApis, GetAuthorizers` | <api_id>/<authorizer_id> |
| `aws_apigatewayv2_route_response` | `GetApis, GetRoutes, GetRouteResponses` | <api_id>/<route_id>/<response_id> |
| `aws_sqs_queue` | `ListQueues` | queue URL |
| `aws_sqs_queue_policy` | `ListQueues, GetQueueAttributes(Policy)` | queue URL |
| `aws_sns_topic` | `ListTopics` | topic ARN |
| `aws_sns_topic_policy` | `ListTopics, GetTopicAttributes(Policy)` | topic ARN |
| `aws_dynamodb_table` | `ListTables, DescribeTable` | table name |
| `aws_ecr_repository` | `DescribeRepositories` | repository name |
| `aws_ecr_lifecycle_policy` | `DescribeRepositories, GetLifecyclePolicy` | repository name |
| `aws_ecr_repository_policy` | `DescribeRepositories, GetRepositoryPolicy` | repository name |
| `aws_secretsmanager_secret` | `ListSecrets` | secret ARN |
| `aws_secretsmanager_secret_version` | `ListSecrets, DescribeSecret, GetSecretValue (metadata only)` | secret ARN |
| `aws_ssm_parameter` | `DescribeParameters, GetParameter (metadata only)` | parameter name |
| `aws_wafv2_web_acl` | `ListWebACLs (REGIONAL and CLOUDFRONT)` | <id>/<name>/<scope> |
| `aws_wafv2_web_acl_association` | `ListWebACLs, ListResourcesForWebACL` | <web_acl_arn>/<resource_arn> |

Secrets are never read into the audit: `aws_secretsmanager_secret_version` and `aws_ssm_parameter` call the value read only to prove the parameter or secret exists, and no value reaches stdout, the report or an error message. Every discovery call is a `List*`, `Describe*` or `Get*` read; `import audit` and `import generate` issue no mutating AWS call and never write to the state bucket.
