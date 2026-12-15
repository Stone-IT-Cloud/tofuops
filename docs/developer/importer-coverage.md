# Importer coverage

This guide maps every resource type the import audit supports to the read-only discovery calls it issues and the import id it writes, so you can tell at a glance what `tofuops import audit` reaches and where a new adapter belongs. `internal/importer/ids.go` is the owner of this table in code; `internal/importer/discover_test.go` seeds every type through the fakes and fails when a supported type has no working adapter, and `internal/workflows/import_docs_test.go` fails when this document drifts from the code.

## Discovery adapters

Every discovery call goes through the read-only ports in `internal/awsapi`: the existing per-service ports (`BucketAPI`, `KMSAPI`, `IAMAPI`, `DynamoAPI`, `SSMAPI`, `SecretsManagerAPI`) gained the list and describe methods the audit needs, and the new services live behind `DiscoveryAPI` (`internal/awsapi/discovery_ports.go`), implemented once by `RealDiscovery` (`internal/awsapi/discovery_real.go`) and once by `FakeDiscovery` (`internal/awsapi/fakes/discovery.go`). No package other than `internal/awsapi` imports an AWS SDK client.

Discovery only runs for types the repository declares: `importer.Discover` receives the declared types and each service group returns immediately when none of its types is wanted. A failing service is recorded in `errors[]` with its service name and method while the remaining services keep going, which is what makes a partial audit usable.

| Type | Discovery calls | Import id | Service group |
|------|-----------------|-----------|---------------|
| `aws_s3_bucket` | `ListBuckets, GetBucketTags` | bucket name | `s3` |
| `aws_s3_bucket_public_access_block` | `ListBuckets, GetPublicAccessBlock` | bucket name | `s3` |
| `aws_s3_bucket_policy` | `ListBuckets, GetBucketPolicy` | bucket name | `s3` |
| `aws_s3_bucket_versioning` | `ListBuckets, GetBucketVersioning` | bucket name | `s3` |
| `aws_s3_bucket_server_side_encryption_configuration` | `ListBuckets, GetBucketEncryption` | bucket name | `s3` |
| `aws_s3_bucket_lifecycle_configuration` | `ListBuckets, GetLifecycleConfiguration` | bucket name | `s3` |
| `aws_s3_bucket_logging` | `ListBuckets, GetBucketLogging` | bucket name | `s3` |
| `aws_s3_bucket_ownership_controls` | `ListBuckets, GetBucketOwnershipControls` | bucket name | `s3` |
| `aws_s3_bucket_acl` | `ListBuckets, GetBucketAcl` | bucket name | `s3` |
| `aws_s3_bucket_website_configuration` | `ListBuckets, GetBucketWebsite` | bucket name | `s3` |
| `aws_s3_bucket_cors_configuration` | `ListBuckets, GetBucketCors` | bucket name | `s3` |
| `aws_s3_bucket_object_lock_configuration` | `ListBuckets, GetObjectLockConfiguration` | bucket name | `s3` |
| `aws_s3_bucket_replication_configuration` | `ListBuckets, GetBucketReplication` | bucket name | `s3` |
| `aws_route53_zone` | `ListHostedZones` | zone id without /hostedzone/ | `route53` |
| `aws_route53_record` | `ListHostedZones, ListResourceRecordSets` | <zone_id>_<name>_<type>[_<set_identifier>] | `route53` |
| `aws_acm_certificate` | `ListCertificates (us-east-1 and the configured region)` | certificate ARN | `acm` |
| `aws_cloudfront_distribution` | `ListDistributions` | distribution id | `cloudfront` |
| `aws_cloudfront_function` | `ListFunctions` | function name | `cloudfront` |
| `aws_cloudfront_origin_access_identity` | `ListCloudFrontOriginAccessIdentities` | origin access identity id | `cloudfront` |
| `aws_cloudfront_origin_access_control` | `ListOriginAccessControls` | origin access control id | `cloudfront` |
| `aws_cloudfront_cache_policy` | `ListCachePolicies` | cache policy id | `cloudfront` |
| `aws_kms_key` | `ListKeys, DescribeKey` | key id | `kms` |
| `aws_kms_alias` | `ListAliases` | alias name | `kms` |
| `aws_kms_key_policy` | `ListKeys, GetKeyPolicy` | key id | `kms` |
| `aws_cloudwatch_log_group` | `DescribeLogGroups` | log group name | `logs` |
| `aws_cloudwatch_metric_alarm` | `DescribeAlarms` | alarm name | `cloudwatch` |
| `aws_cloudwatch_log_metric_filter` | `DescribeLogGroups, DescribeMetricFilters` | <log_group>:<filter_name> | `logs` |
| `aws_cloudwatch_log_resource_policy` | `DescribeResourcePolicies` | policy name | `logs` |
| `aws_iam_role` | `ListRoles` | role name | `iam` |
| `aws_iam_policy` | `ListPolicies (scope Local)` | policy ARN | `iam` |
| `aws_iam_role_policy` | `ListRoles, ListRolePolicies, GetRolePolicy` | <role_name>:<policy_name> | `iam` |
| `aws_iam_role_policy_attachment` | `ListRoles, ListAttachedRolePolicies` | <role_name>/<policy_arn> | `iam` |
| `aws_iam_instance_profile` | `ListInstanceProfiles` | instance profile name | `iam` |
| `aws_iam_openid_connect_provider` | `ListOpenIDConnectProviders, GetOpenIDConnectProvider` | provider ARN | `iam` |
| `aws_lambda_function` | `ListFunctions` | function name | `lambda` |
| `aws_lambda_permission` | `ListFunctions, GetPolicy` | <function_name>/<statement_id> | `lambda` |
| `aws_lambda_event_source_mapping` | `ListEventSourceMappings` | mapping UUID | `lambda` |
| `aws_apigatewayv2_api` | `GetApis` | API id | `apigatewayv2` |
| `aws_apigatewayv2_stage` | `GetApis, GetStages` | <api_id>/<stage_name> | `apigatewayv2` |
| `aws_apigatewayv2_route` | `GetApis, GetRoutes` | <api_id>/<route_id> | `apigatewayv2` |
| `aws_apigatewayv2_integration` | `GetApis, GetIntegrations` | <api_id>/<integration_id> | `apigatewayv2` |
| `aws_apigatewayv2_authorizer` | `GetApis, GetAuthorizers` | <api_id>/<authorizer_id> | `apigatewayv2` |
| `aws_apigatewayv2_route_response` | `GetApis, GetRoutes, GetRouteResponses` | <api_id>/<route_id>/<response_id> | `apigatewayv2` |
| `aws_sqs_queue` | `ListQueues` | queue URL | `sqs` |
| `aws_sqs_queue_policy` | `ListQueues, GetQueueAttributes(Policy)` | queue URL | `sqs` |
| `aws_sns_topic` | `ListTopics` | topic ARN | `sns` |
| `aws_sns_topic_policy` | `ListTopics, GetTopicAttributes(Policy)` | topic ARN | `sns` |
| `aws_dynamodb_table` | `ListTables, DescribeTable` | table name | `dynamodb` |
| `aws_ecr_repository` | `DescribeRepositories` | repository name | `ecr` |
| `aws_ecr_lifecycle_policy` | `DescribeRepositories, GetLifecyclePolicy` | repository name | `ecr` |
| `aws_ecr_repository_policy` | `DescribeRepositories, GetRepositoryPolicy` | repository name | `ecr` |
| `aws_secretsmanager_secret` | `ListSecrets` | secret ARN | `secretsmanager` |
| `aws_secretsmanager_secret_version` | `ListSecrets, DescribeSecret, GetSecretValue (metadata only)` | secret ARN | `secretsmanager` |
| `aws_ssm_parameter` | `DescribeParameters, GetParameter (metadata only)` | parameter name | `ssm` |
| `aws_wafv2_web_acl` | `ListWebACLs (REGIONAL and CLOUDFRONT)` | <id>/<name>/<scope> | `wafv2` |
| `aws_wafv2_web_acl_association` | `ListWebACLs, ListResourcesForWebACL` | <web_acl_arn>/<resource_arn> | `wafv2` |

## Not supported

Any declared type outside the table above is reported in `unsupported_types[]` with its provider prefix and `live_count: -1`. Non-AWS providers such as `grafana_dashboard` are never discovered: the audit has no adapter for them and `next_actions[]` tells the operator to import them manually.

## Not importable

| Type | Action | Reason |
|------|--------|--------|
| `random_id` | `freeze` | generated value with no live AWS resource: keep it in HCL and freeze its current state |
| `random_password` | `freeze` | generated value with no live AWS resource: keep it in HCL and freeze its current state |
| `terraform_data` | `skip` | Terraform bookkeeping resource with nothing to import from AWS |
| `time_sleep` | `skip` | local timing resource with nothing to import from AWS |
| `aws_acm_certificate_validation` | `skip` | validation marker without an import id of its own |

## Adding a type

1. Add the discovery calls to the matching port in `internal/awsapi` (or to `DiscoveryAPI`), the real adapter and the fake, and cover the fake in `internal/awsapi/fakes/discovery_test.go`.
2. Add the `TypeSpec` row to `supportedTypes` in `internal/importer/ids.go`: service group, documented discovery calls, import id format and the literal HCL attributes that build the candidate key.
3. Add a discovery step in `internal/importer/discover.go` that emits `LiveResource` values with the identity and attributes the matcher compares.
4. Add the fixture to `internal/importer/discover_test.go`: the coverage test fails until every supported type produces its documented identity from seeded fakes.
5. Add the row to this document and to the table in `docs/user/import.md`.
