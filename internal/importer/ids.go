// Package importer audits live AWS resources against the resources an OpenTofu
// repository declares and renders the import blocks that rebuild its state. It
// never guesses: every match carries the evidence that produced it, the import
// id is always a live identity AWS reported, and anything the audit cannot
// place is listed as unmapped, unsupported, missing or not importable instead
// of being silently dropped.
package importer

import (
	"slices"
	"strings"
)

// Discovery service names. They group the discovery calls of the audit and name
// the service in errors[] when one of them fails.
const (
	ServiceS3             = "s3"
	ServiceRoute53        = "route53"
	ServiceACM            = "acm"
	ServiceCloudFront     = "cloudfront"
	ServiceKMS            = "kms"
	ServiceLogs           = "logs"
	ServiceCloudWatch     = "cloudwatch"
	ServiceIAM            = "iam"
	ServiceLambda         = "lambda"
	ServiceAPIGateway     = "apigatewayv2"
	ServiceSQS            = "sqs"
	ServiceSNS            = "sns"
	ServiceDynamoDB       = "dynamodb"
	ServiceECR            = "ecr"
	ServiceSecretsManager = "secretsmanager"
	ServiceSSM            = "ssm"
	ServiceWAFv2          = "wafv2"
)

// Import actions of a non-importable type.
const (
	ActionFreeze = "freeze"
	ActionSkip   = "skip"
)

// Attribute names the type table and the discovery adapters share.
const (
	attrAPIID        = "api_id"
	attrBucket       = "bucket"
	attrComment      = "comment"
	attrFunctionName = "function_name"
	attrName         = "name"
	attrRepository   = "repository"
	attrRole         = "role"
)

// Resource types named by the table, the adapters and the classification more
// than once.
const (
	typeAPIGatewayAPI           = "aws_apigatewayv2_api"
	typeAPIGatewayAuthorizer    = "aws_apigatewayv2_authorizer"
	typeAPIGatewayIntegration   = "aws_apigatewayv2_integration"
	typeAPIGatewayRoute         = "aws_apigatewayv2_route"
	typeAPIGatewayRouteResponse = "aws_apigatewayv2_route_response"
	typeAPIGatewayStage         = "aws_apigatewayv2_stage"
	typeS3Bucket                = "aws_s3_bucket"
)

// Import id formats shared by several resource types.
const (
	importIDBucketName     = "bucket name"
	importIDRepositoryName = "repository name"
)

// TypeSpec is the single owner of what tofuops knows about one supported
// resource type: the AWS calls that discover it, the import id format the
// provider expects, and the literal HCL attributes that identify one instance.
type TypeSpec struct {
	// Type is the OpenTofu resource type, such as aws_s3_bucket.
	Type string
	// Service groups the discovery call, see the Service* constants.
	Service string
	// Discovery names the read-only AWS calls the adapter issues.
	Discovery string
	// ImportID documents the import id format.
	ImportID string
	// Attrs are the literal HCL attributes that build the candidate key. A
	// target whose literal attributes are missing one of them yields no
	// candidate and relies on tag evidence instead.
	Attrs []string
	// Join is the separator between the attribute values of the candidate key.
	Join string
	// Normalize canonicalises one attribute value on both sides of a match. A
	// nil function leaves the value untouched.
	Normalize func(attr, value string) string
}

// trimTrailingDot removes the fully qualified DNS dot Route 53 adds to names.
func trimTrailingDot(attr, value string) string {
	if attr != attrName {
		return value
	}
	return strings.TrimSuffix(value, ".")
}

// supportedTypes is the rule table of every resource type the audit can
// discover and import. The order is documentation; Lookup sorts by type.
var supportedTypes = []TypeSpec{
	// S3: buckets and their per-bucket configurations.
	{Type: typeS3Bucket, Service: ServiceS3, Discovery: "ListBuckets, GetBucketTags", ImportID: importIDBucketName, Attrs: []string{attrBucket}},
	{Type: "aws_s3_bucket_public_access_block", Service: ServiceS3, Discovery: "ListBuckets, GetPublicAccessBlock", ImportID: importIDBucketName, Attrs: []string{attrBucket}},
	{Type: "aws_s3_bucket_policy", Service: ServiceS3, Discovery: "ListBuckets, GetBucketPolicy", ImportID: importIDBucketName, Attrs: []string{attrBucket}},
	{Type: "aws_s3_bucket_versioning", Service: ServiceS3, Discovery: "ListBuckets, GetBucketVersioning", ImportID: importIDBucketName, Attrs: []string{attrBucket}},
	{Type: "aws_s3_bucket_server_side_encryption_configuration", Service: ServiceS3, Discovery: "ListBuckets, GetBucketEncryption", ImportID: importIDBucketName, Attrs: []string{attrBucket}},
	{Type: "aws_s3_bucket_lifecycle_configuration", Service: ServiceS3, Discovery: "ListBuckets, GetLifecycleConfiguration", ImportID: importIDBucketName, Attrs: []string{attrBucket}},
	{Type: "aws_s3_bucket_logging", Service: ServiceS3, Discovery: "ListBuckets, GetBucketLogging", ImportID: importIDBucketName, Attrs: []string{attrBucket}},
	{Type: "aws_s3_bucket_ownership_controls", Service: ServiceS3, Discovery: "ListBuckets, GetBucketOwnershipControls", ImportID: importIDBucketName, Attrs: []string{attrBucket}},
	{Type: "aws_s3_bucket_acl", Service: ServiceS3, Discovery: "ListBuckets, GetBucketAcl", ImportID: importIDBucketName, Attrs: []string{attrBucket}},
	{Type: "aws_s3_bucket_website_configuration", Service: ServiceS3, Discovery: "ListBuckets, GetBucketWebsite", ImportID: importIDBucketName, Attrs: []string{attrBucket}},
	{Type: "aws_s3_bucket_cors_configuration", Service: ServiceS3, Discovery: "ListBuckets, GetBucketCors", ImportID: importIDBucketName, Attrs: []string{attrBucket}},
	{Type: "aws_s3_bucket_object_lock_configuration", Service: ServiceS3, Discovery: "ListBuckets, GetObjectLockConfiguration", ImportID: importIDBucketName, Attrs: []string{attrBucket}},
	{Type: "aws_s3_bucket_replication_configuration", Service: ServiceS3, Discovery: "ListBuckets, GetBucketReplication", ImportID: importIDBucketName, Attrs: []string{attrBucket}},

	// Route 53.
	{Type: "aws_route53_zone", Service: ServiceRoute53, Discovery: "ListHostedZones", ImportID: "zone id without /hostedzone/", Attrs: []string{attrName}, Normalize: trimTrailingDot},
	{Type: "aws_route53_record", Service: ServiceRoute53, Discovery: "ListHostedZones, ListResourceRecordSets", ImportID: "<zone_id>_<name>_<type>[_<set_identifier>]", Attrs: []string{"zone_id", attrName, "type", "set_identifier"}, Join: "_", Normalize: trimTrailingDot},

	// ACM.
	{Type: "aws_acm_certificate", Service: ServiceACM, Discovery: "ListCertificates (us-east-1 and the configured region)", ImportID: "certificate ARN", Attrs: []string{"domain_name"}},

	// CloudFront.
	{Type: "aws_cloudfront_distribution", Service: ServiceCloudFront, Discovery: "ListDistributions", ImportID: "distribution id", Attrs: []string{attrComment}},
	{Type: "aws_cloudfront_function", Service: ServiceCloudFront, Discovery: "ListFunctions", ImportID: "function name", Attrs: []string{attrName}},
	{Type: "aws_cloudfront_origin_access_identity", Service: ServiceCloudFront, Discovery: "ListCloudFrontOriginAccessIdentities", ImportID: "origin access identity id", Attrs: []string{attrComment}},
	{Type: "aws_cloudfront_origin_access_control", Service: ServiceCloudFront, Discovery: "ListOriginAccessControls", ImportID: "origin access control id", Attrs: []string{attrName}},
	{Type: "aws_cloudfront_cache_policy", Service: ServiceCloudFront, Discovery: "ListCachePolicies", ImportID: "cache policy id", Attrs: []string{attrName}},

	// KMS.
	{Type: "aws_kms_key", Service: ServiceKMS, Discovery: "ListKeys, DescribeKey", ImportID: "key id", Attrs: []string{"description"}},
	{Type: "aws_kms_alias", Service: ServiceKMS, Discovery: "ListAliases", ImportID: "alias name", Attrs: []string{attrName}},
	{Type: "aws_kms_key_policy", Service: ServiceKMS, Discovery: "ListKeys, GetKeyPolicy", ImportID: "key id", Attrs: []string{"key_id"}},

	// CloudWatch Logs and CloudWatch.
	{Type: "aws_cloudwatch_log_group", Service: ServiceLogs, Discovery: "DescribeLogGroups", ImportID: "log group name", Attrs: []string{attrName}},
	{Type: "aws_cloudwatch_metric_alarm", Service: ServiceCloudWatch, Discovery: "DescribeAlarms", ImportID: "alarm name", Attrs: []string{"alarm_name"}},
	{Type: "aws_cloudwatch_log_metric_filter", Service: ServiceLogs, Discovery: "DescribeLogGroups, DescribeMetricFilters", ImportID: "<log_group>:<filter_name>", Attrs: []string{"log_group_name", attrName}, Join: ":"},
	{Type: "aws_cloudwatch_log_resource_policy", Service: ServiceLogs, Discovery: "DescribeResourcePolicies", ImportID: "policy name", Attrs: []string{"policy_name"}},

	// IAM.
	{Type: "aws_iam_role", Service: ServiceIAM, Discovery: "ListRoles", ImportID: "role name", Attrs: []string{attrName}},
	{Type: "aws_iam_policy", Service: ServiceIAM, Discovery: "ListPolicies (scope Local)", ImportID: "policy ARN", Attrs: []string{attrName}},
	{Type: "aws_iam_role_policy", Service: ServiceIAM, Discovery: "ListRoles, ListRolePolicies, GetRolePolicy", ImportID: "<role_name>:<policy_name>", Attrs: []string{attrRole, attrName}, Join: ":"},
	{Type: "aws_iam_role_policy_attachment", Service: ServiceIAM, Discovery: "ListRoles, ListAttachedRolePolicies", ImportID: "<role_name>/<policy_arn>", Attrs: []string{attrRole, "policy_arn"}, Join: "/"},
	{Type: "aws_iam_instance_profile", Service: ServiceIAM, Discovery: "ListInstanceProfiles", ImportID: "instance profile name", Attrs: []string{attrName}},
	{Type: "aws_iam_openid_connect_provider", Service: ServiceIAM, Discovery: "ListOpenIDConnectProviders, GetOpenIDConnectProvider", ImportID: "provider ARN", Attrs: []string{"url"}},

	// Lambda.
	{Type: "aws_lambda_function", Service: ServiceLambda, Discovery: "ListFunctions", ImportID: "function name", Attrs: []string{attrFunctionName}},
	{Type: "aws_lambda_permission", Service: ServiceLambda, Discovery: "ListFunctions, GetPolicy", ImportID: "<function_name>/<statement_id>", Attrs: []string{attrFunctionName, "statement_id"}, Join: "/"},
	{Type: "aws_lambda_event_source_mapping", Service: ServiceLambda, Discovery: "ListEventSourceMappings", ImportID: "mapping UUID", Attrs: nil},

	// API Gateway v2.
	{Type: typeAPIGatewayAPI, Service: ServiceAPIGateway, Discovery: "GetApis", ImportID: "API id", Attrs: []string{attrName}},
	{Type: typeAPIGatewayStage, Service: ServiceAPIGateway, Discovery: "GetApis, GetStages", ImportID: "<api_id>/<stage_name>", Attrs: []string{attrAPIID, attrName}, Join: "/"},
	{Type: typeAPIGatewayRoute, Service: ServiceAPIGateway, Discovery: "GetApis, GetRoutes", ImportID: "<api_id>/<route_id>", Attrs: []string{attrAPIID, "route_key"}, Join: "/"},
	{Type: typeAPIGatewayIntegration, Service: ServiceAPIGateway, Discovery: "GetApis, GetIntegrations", ImportID: "<api_id>/<integration_id>", Attrs: []string{attrAPIID}},
	{Type: typeAPIGatewayAuthorizer, Service: ServiceAPIGateway, Discovery: "GetApis, GetAuthorizers", ImportID: "<api_id>/<authorizer_id>", Attrs: []string{attrAPIID, attrName}, Join: "/"},
	{Type: typeAPIGatewayRouteResponse, Service: ServiceAPIGateway, Discovery: "GetApis, GetRoutes, GetRouteResponses", ImportID: "<api_id>/<route_id>/<response_id>", Attrs: []string{attrAPIID, "route_id"}, Join: "/"},

	// SQS and SNS.
	{Type: "aws_sqs_queue", Service: ServiceSQS, Discovery: "ListQueues", ImportID: "queue URL", Attrs: []string{attrName}},
	{Type: "aws_sqs_queue_policy", Service: ServiceSQS, Discovery: "ListQueues, GetQueueAttributes(Policy)", ImportID: "queue URL", Attrs: []string{"queue_url"}},
	{Type: "aws_sns_topic", Service: ServiceSNS, Discovery: "ListTopics", ImportID: "topic ARN", Attrs: []string{attrName}},
	{Type: "aws_sns_topic_policy", Service: ServiceSNS, Discovery: "ListTopics, GetTopicAttributes(Policy)", ImportID: "topic ARN", Attrs: []string{"arn"}},

	// DynamoDB.
	{Type: "aws_dynamodb_table", Service: ServiceDynamoDB, Discovery: "ListTables, DescribeTable", ImportID: "table name", Attrs: []string{attrName}},

	// ECR.
	{Type: "aws_ecr_repository", Service: ServiceECR, Discovery: "DescribeRepositories", ImportID: importIDRepositoryName, Attrs: []string{attrName}},
	{Type: "aws_ecr_lifecycle_policy", Service: ServiceECR, Discovery: "DescribeRepositories, GetLifecyclePolicy", ImportID: importIDRepositoryName, Attrs: []string{attrRepository}},
	{Type: "aws_ecr_repository_policy", Service: ServiceECR, Discovery: "DescribeRepositories, GetRepositoryPolicy", ImportID: importIDRepositoryName, Attrs: []string{attrRepository}},

	// Secrets Manager and SSM.
	{Type: "aws_secretsmanager_secret", Service: ServiceSecretsManager, Discovery: "ListSecrets", ImportID: "secret ARN", Attrs: []string{attrName}},
	{Type: "aws_secretsmanager_secret_version", Service: ServiceSecretsManager, Discovery: "ListSecrets, DescribeSecret, GetSecretValue (metadata only)", ImportID: "secret ARN", Attrs: []string{"secret_id"}},
	{Type: "aws_ssm_parameter", Service: ServiceSSM, Discovery: "DescribeParameters, GetParameter (metadata only)", ImportID: "parameter name", Attrs: []string{attrName}},

	// WAFv2.
	{Type: "aws_wafv2_web_acl", Service: ServiceWAFv2, Discovery: "ListWebACLs (REGIONAL and CLOUDFRONT)", ImportID: "<id>/<name>/<scope>", Attrs: []string{attrName, "scope"}, Join: "/"},
	{Type: "aws_wafv2_web_acl_association", Service: ServiceWAFv2, Discovery: "ListWebACLs, ListResourcesForWebACL", ImportID: "<web_acl_arn>/<resource_arn>", Attrs: []string{"web_acl_arn", "resource_arn"}, Join: "/"},
}

// Rule describes a declared type that never has an import id: what to do with
// it and why.
type Rule struct {
	Type   string
	Action string
	Reason string
}

// nonImportableTypes is the single owner of the declared types that have no
// import id: generated values are frozen in state and local-only resources are
// skipped.
var nonImportableTypes = []Rule{
	{Type: "random_id", Action: ActionFreeze, Reason: "generated value with no live AWS resource: keep it in HCL and freeze its current state"},
	{Type: "random_password", Action: ActionFreeze, Reason: "generated value with no live AWS resource: keep it in HCL and freeze its current state"},
	{Type: "terraform_data", Action: ActionSkip, Reason: "Terraform bookkeeping resource with nothing to import from AWS"},
	{Type: "time_sleep", Action: ActionSkip, Reason: "local timing resource with nothing to import from AWS"},
	{Type: "aws_acm_certificate_validation", Action: ActionSkip, Reason: "validation marker without an import id of its own"},
}

// specIndex indexes supportedTypes by resource type.
var specIndex = buildSpecIndex()

// buildSpecIndex maps every supported type to its spec.
func buildSpecIndex() map[string]TypeSpec {
	index := make(map[string]TypeSpec, len(supportedTypes))
	for _, spec := range supportedTypes {
		index[spec.Type] = spec
	}
	return index
}

// Lookup returns the spec of a supported resource type.
func Lookup(resourceType string) (TypeSpec, bool) {
	spec, ok := specIndex[resourceType]
	return spec, ok
}

// SupportedTypes returns the sorted supported resource types.
func SupportedTypes() []string {
	types := make([]string, 0, len(specIndex))
	for resourceType := range specIndex {
		types = append(types, resourceType)
	}
	slices.Sort(types)
	return types
}

// Specs returns every supported type spec ordered by type, which is what the
// coverage documentation is rendered from.
func Specs() []TypeSpec {
	specs := make([]TypeSpec, 0, len(supportedTypes))
	for _, resourceType := range SupportedTypes() {
		specs = append(specs, specIndex[resourceType])
	}
	return specs
}

// NonImportables returns the non-importable type table ordered by type.
func NonImportables() []Rule {
	out := slices.Clone(nonImportableTypes)
	slices.SortFunc(out, func(a, b Rule) int { return strings.Compare(a.Type, b.Type) })
	return out
}

// nonImportableIndex indexes nonImportableTypes by type.
var nonImportableIndex = buildNonImportableIndex()

// buildNonImportableIndex maps every non-importable type to its entry.
func buildNonImportableIndex() map[string]Rule {
	index := make(map[string]Rule, len(nonImportableTypes))
	for _, entry := range nonImportableTypes {
		index[entry.Type] = entry
	}
	return index
}

// LookupNonImportable reports whether a resource type cannot be imported, and
// which action applies to it.
func LookupNonImportable(resourceType string) (Rule, bool) {
	entry, ok := nonImportableIndex[resourceType]
	return entry, ok
}

// Provider returns the provider prefix of a resource type, which is the part
// before the first underscore: aws_s3_bucket belongs to aws, grafana_dashboard
// to grafana.
func Provider(resourceType string) string {
	provider, _, found := strings.Cut(resourceType, "_")
	if !found {
		return resourceType
	}
	return provider
}

// candidateKey builds the canonical key of a target or of a live instance from
// the identity attributes of a spec. It returns false when one of the required
// attributes is missing or empty, so an incomplete declaration never matches
// anything by accident.
func candidateKey(spec TypeSpec, attrs map[string]string) (string, []string, bool) {
	parts := make([]string, 0, len(spec.Attrs))
	evidence := make([]string, 0, len(spec.Attrs))
	for _, attr := range spec.Attrs {
		value, ok := attrs[attr]
		if !ok || value == "" {
			return "", nil, false
		}
		if spec.Normalize != nil {
			value = spec.Normalize(attr, value)
		}
		parts = append(parts, value)
		evidence = append(evidence, attr+"="+value)
	}
	return strings.Join(parts, spec.Join), evidence, true
}
