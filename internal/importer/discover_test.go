package importer_test

import (
	"context"
	"slices"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/importer"
)

// discoveryCase seeds the fakes of one supported type and expects one live
// resource with the documented import id.
type discoveryCase struct {
	typeName     string
	seed         func(ctx context.Context, ports *testPorts)
	wantIdentity string
}

// s3DiscoveryCases seeds the S3 buckets and their per-bucket configurations.
func s3DiscoveryCases() []discoveryCase {
	return []discoveryCase{
		{"aws_s3_bucket", func(_ context.Context, p *testPorts) { seedBucket(p.bucket) }, bucketName},
	}
}

// edgeDiscoveryCases seeds the Route 53, ACM and CloudFront fixtures.
func edgeDiscoveryCases() []discoveryCase {
	return []discoveryCase{
		{"aws_route53_zone", func(_ context.Context, p *testPorts) {
			p.discovery.HostedZones = []awsapi.HostedZone{{ID: "Z123", Name: "example.com."}}
		}, "Z123"},
		{"aws_route53_record", func(_ context.Context, p *testPorts) {
			p.discovery.HostedZones = []awsapi.HostedZone{{ID: "Z123", Name: "example.com."}}
			p.discovery.RecordSets = map[string][]awsapi.RecordSet{
				"Z123": {{ZoneID: "Z123", Name: "www.example.com.", Type: "A"}},
			}
		}, "Z123_www.example.com_A"},
		{"aws_acm_certificate", func(_ context.Context, p *testPorts) {
			p.discovery.Certificates = []awsapi.Certificate{{
				ARN:        "arn:aws:acm:" + testRegion + ":" + testAccount + ":certificate/abc",
				DomainName: "example.com",
			}}
		}, "arn:aws:acm:" + testRegion + ":" + testAccount + ":certificate/abc"},
		{"aws_cloudfront_distribution", func(_ context.Context, p *testPorts) {
			p.discovery.Distributions = []awsapi.Distribution{{ID: "E1", Comment: "site"}}
		}, "E1"},
		{"aws_cloudfront_function", func(_ context.Context, p *testPorts) {
			p.discovery.CloudFrontFunctions = []string{"rewrite"}
		}, "rewrite"},
		{"aws_cloudfront_origin_access_identity", func(_ context.Context, p *testPorts) {
			p.discovery.OriginAccessIdentities = []string{"E2"}
		}, "E2"},
		{"aws_cloudfront_origin_access_control", func(_ context.Context, p *testPorts) {
			p.discovery.OriginAccessControls = []awsapi.NamedID{{ID: "E3", Name: "site"}}
		}, "E3"},
		{"aws_cloudfront_cache_policy", func(_ context.Context, p *testPorts) {
			p.discovery.CachePolicies = []awsapi.NamedID{{ID: "cp1", Name: "managed"}}
		}, "cp1"},
	}
}

// opsDiscoveryCases seeds the KMS, CloudWatch Logs, CloudWatch and IAM fixtures.
func opsDiscoveryCases() []discoveryCase {
	return []discoveryCase{
		{"aws_kms_key", func(_ context.Context, p *testPorts) {
			p.kms.SeedKey(awsapi.KeyMetadata{KeyID: keyID, Description: "site key", Spec: awsapi.KeySpecSymmetricDefault, Enabled: true})
		}, keyID},
		{"aws_kms_alias", func(_ context.Context, p *testPorts) {
			p.kms.SeedAlias("alias/site", keyID)
		}, "alias/site"},
		{"aws_kms_key_policy", func(ctx context.Context, p *testPorts) {
			p.kms.SeedKey(awsapi.KeyMetadata{KeyID: keyID, Description: "site key", Spec: awsapi.KeySpecSymmetricDefault, Enabled: true})
			if err := p.kms.PutKeyPolicy(ctx, keyID, "default", `{"Version":"2012-10-17"}`); err != nil {
				panic(err)
			}
		}, keyID},
		{"aws_cloudwatch_log_group", func(_ context.Context, p *testPorts) {
			p.discovery.LogGroups = []string{"/aws/lambda/fn"}
		}, "/aws/lambda/fn"},
		{"aws_cloudwatch_metric_alarm", func(_ context.Context, p *testPorts) {
			p.discovery.Alarms = []string{"high-errors"}
		}, "high-errors"},
		{"aws_cloudwatch_log_metric_filter", func(_ context.Context, p *testPorts) {
			p.discovery.LogGroups = []string{"/aws/lambda/fn"}
			p.discovery.MetricFilters = map[string][]string{"/aws/lambda/fn": {"errors"}}
		}, "/aws/lambda/fn:errors"},
		{"aws_cloudwatch_log_resource_policy", func(_ context.Context, p *testPorts) {
			p.discovery.LogResourcePolicies = []string{"policy"}
		}, "policy"},
		{"aws_iam_role", func(_ context.Context, p *testPorts) {
			p.iam.SeedRole(awsapi.Role{Name: "tofuops-plan"})
		}, "tofuops-plan"},
		{"aws_iam_policy", func(_ context.Context, p *testPorts) {
			p.iam.SeedManagedPolicy(testSitePolicyARN(), "{}")
		}, testSitePolicyARN()},
		{"aws_iam_role_policy", func(ctx context.Context, p *testPorts) {
			p.iam.SeedRole(awsapi.Role{Name: "tofuops-plan"})
			if err := p.iam.PutRolePolicy(ctx, "tofuops-plan", "inline", "{}"); err != nil {
				panic(err)
			}
		}, "tofuops-plan:inline"},
		{"aws_iam_role_policy_attachment", func(ctx context.Context, p *testPorts) {
			p.iam.SeedRole(awsapi.Role{Name: "tofuops-plan"})
			if err := p.iam.AttachRolePolicy(ctx, "tofuops-plan", testSitePolicyARN()); err != nil {
				panic(err)
			}
		}, "tofuops-plan/" + testSitePolicyARN()},
		{"aws_iam_instance_profile", func(_ context.Context, p *testPorts) {
			p.iam.SeedInstanceProfile("site-profile")
		}, "site-profile"},
		{"aws_iam_openid_connect_provider", func(_ context.Context, p *testPorts) {
			p.iam.SeedOpenIDProvider(awsapi.OpenIDProvider{
				ARN: "arn:aws:iam::" + testAccount + ":oidc-provider/token.actions.githubusercontent.com",
				URL: "https://token.actions.githubusercontent.com",
			})
		}, "arn:aws:iam::" + testAccount + ":oidc-provider/token.actions.githubusercontent.com"},
	}
}

// lambdaDiscoveryCases seeds the Lambda function fixtures.
func lambdaDiscoveryCases() []discoveryCase {
	return []discoveryCase{
		{"aws_s3_bucket_public_access_block", func(_ context.Context, p *testPorts) {
			seedBucket(p.bucket)
			p.bucket.SeedPublicAccessBlock(bucketName, awsapi.PublicAccessBlock{BlockPublicACLs: true})
		}, bucketName},
		{"aws_s3_bucket_policy", func(_ context.Context, p *testPorts) {
			seedBucket(p.bucket)
			p.bucket.SeedPolicy(bucketName, `{"Version":"2012-10-17"}`)
		}, bucketName},
		{"aws_s3_bucket_versioning", func(_ context.Context, p *testPorts) {
			seedBucket(p.bucket)
			p.bucket.SeedVersioning(bucketName, awsapi.VersioningEnabled)
		}, bucketName},
		{"aws_s3_bucket_server_side_encryption_configuration", func(_ context.Context, p *testPorts) {
			seedBucket(p.bucket)
			p.bucket.SeedEncryption(bucketName, awsapi.Encryption{Algorithm: awsapi.EncryptionAES256})
		}, bucketName},
		{"aws_s3_bucket_lifecycle_configuration", func(_ context.Context, p *testPorts) {
			seedBucket(p.bucket)
			p.bucket.SeedLifecycle(bucketName, awsapi.LifecycleRules{AbortIncompleteMultipartUploadDays: 7})
		}, bucketName},
		{"aws_s3_bucket_logging", func(_ context.Context, p *testPorts) {
			seedBucket(p.bucket)
			p.bucket.SeedBucketFeature(bucketName, fakes.BucketLogging)
		}, bucketName},
		{"aws_s3_bucket_ownership_controls", func(_ context.Context, p *testPorts) {
			seedBucket(p.bucket)
			p.bucket.SeedOwnershipControls(bucketName, awsapi.OwnershipControls{ObjectOwnership: awsapi.OwnershipBucketOwnerEnforced})
		}, bucketName},
		{"aws_s3_bucket_acl", func(_ context.Context, p *testPorts) {
			seedBucket(p.bucket)
			p.bucket.SeedBucketFeature(bucketName, fakes.BucketACL)
		}, bucketName},
		{"aws_s3_bucket_website_configuration", func(_ context.Context, p *testPorts) {
			seedBucket(p.bucket)
			p.bucket.SeedBucketFeature(bucketName, fakes.BucketWebsite)
		}, bucketName},
		{"aws_s3_bucket_cors_configuration", func(_ context.Context, p *testPorts) {
			seedBucket(p.bucket)
			p.bucket.SeedBucketFeature(bucketName, fakes.BucketCORS)
		}, bucketName},
		{"aws_s3_bucket_object_lock_configuration", func(_ context.Context, p *testPorts) {
			seedBucket(p.bucket)
			p.bucket.SeedBucketFeature(bucketName, fakes.BucketObjectLock)
		}, bucketName},
		{"aws_s3_bucket_replication_configuration", func(_ context.Context, p *testPorts) {
			seedBucket(p.bucket)
			p.bucket.SeedBucketFeature(bucketName, fakes.BucketReplication)
		}, bucketName},
		{"aws_lambda_function", func(_ context.Context, p *testPorts) {
			p.discovery.Functions = []awsapi.Function{{Name: "fn"}}
		}, "fn"},
		{"aws_lambda_permission", func(_ context.Context, p *testPorts) {
			p.discovery.Functions = []awsapi.Function{{Name: "fn"}}
			p.discovery.FunctionPolicies = map[string][]string{"fn": {"AllowInvoke"}}
		}, "fn/AllowInvoke"},
		{"aws_lambda_event_source_mapping", func(_ context.Context, p *testPorts) {
			p.discovery.EventSourceMappings = []string{"uuid-1"}
		}, "uuid-1"},
	}
}

// apiGatewayDiscoveryCases seeds the API Gateway v2 fixtures.
func apiGatewayDiscoveryCases() []discoveryCase {
	return []discoveryCase{
		{"aws_apigatewayv2_api", func(_ context.Context, p *testPorts) {
			seedAPI(p.discovery)
		}, apiID},
		{"aws_apigatewayv2_stage", func(_ context.Context, p *testPorts) {
			seedAPI(p.discovery)
			p.discovery.Stages = map[string][]awsapi.Stage{apiID: {{APIID: apiID, Name: "$default"}}}
		}, apiID + "/$default"},
		{"aws_apigatewayv2_route", func(_ context.Context, p *testPorts) {
			seedAPI(p.discovery)
			p.discovery.Routes = map[string][]awsapi.Route{apiID: {{APIID: apiID, ID: "r1", Key: "GET /"}}}
		}, apiID + "/r1"},
		{"aws_apigatewayv2_integration", func(_ context.Context, p *testPorts) {
			seedAPI(p.discovery)
			p.discovery.Integrations = map[string][]awsapi.NamedID{apiID: {{ID: "i1", Name: "AWS_PROXY"}}}
		}, apiID + "/i1"},
		{"aws_apigatewayv2_authorizer", func(_ context.Context, p *testPorts) {
			seedAPI(p.discovery)
			p.discovery.Authorizers = map[string][]awsapi.NamedID{apiID: {{ID: "a1", Name: "jwt"}}}
		}, apiID + "/a1"},
		{"aws_apigatewayv2_route_response", func(_ context.Context, p *testPorts) {
			seedAPI(p.discovery)
			p.discovery.Routes = map[string][]awsapi.Route{apiID: {{APIID: apiID, ID: "r1", Key: "GET /"}}}
			p.discovery.RouteResponses = map[string][]string{apiID + "/r1": {"res1"}}
		}, apiID + "/r1/res1"},
	}
}

// messagingDiscoveryCases seeds the SQS and SNS fixtures.
func messagingDiscoveryCases() []discoveryCase {
	return []discoveryCase{
		{"aws_sqs_queue", func(_ context.Context, p *testPorts) {
			p.discovery.Queues = []string{queueURL}
		}, queueURL},
		{"aws_sqs_queue_policy", func(_ context.Context, p *testPorts) {
			p.discovery.Queues = []string{queueURL}
			p.discovery.QueuePolicies = map[string]string{queueURL: "{}"}
		}, queueURL},
		{"aws_sns_topic", func(_ context.Context, p *testPorts) {
			p.discovery.Topics = []string{topicARN}
		}, topicARN},
		{"aws_sns_topic_policy", func(_ context.Context, p *testPorts) {
			p.discovery.Topics = []string{topicARN}
			p.discovery.TopicPolicies = map[string]string{topicARN: "{}"}
		}, topicARN},
	}
}

// dataDiscoveryCases seeds the table, registry, secret, parameter and WAF
// fixtures.
func dataDiscoveryCases() []discoveryCase {
	return []discoveryCase{
		{"aws_dynamodb_table", func(_ context.Context, p *testPorts) {
			p.dynamo.SeedTable(awsapi.Table{Name: "site-table"})
		}, "site-table"},
		{"aws_ecr_repository", func(_ context.Context, p *testPorts) {
			p.discovery.Repositories = []string{"site"}
		}, "site"},
		{"aws_ecr_lifecycle_policy", func(_ context.Context, p *testPorts) {
			p.discovery.Repositories = []string{"site"}
			p.discovery.LifecyclePolicies = map[string]string{"site": "{}"}
		}, "site"},
		{"aws_ecr_repository_policy", func(_ context.Context, p *testPorts) {
			p.discovery.Repositories = []string{"site"}
			p.discovery.RepositoryPolicies = map[string]string{"site": "{}"}
		}, "site"},
		{"aws_secretsmanager_secret", func(_ context.Context, p *testPorts) {
			p.secrets.SeedSecret("linia/app", "value")
		}, testSecretARN("linia/app")},
		{"aws_secretsmanager_secret_version", func(_ context.Context, p *testPorts) {
			p.secrets.SeedSecret("linia/app", "value")
		}, testSecretARN("linia/app")},
		{"aws_ssm_parameter", func(_ context.Context, p *testPorts) {
			p.ssm.SeedParameter(awsapi.Parameter{Name: "/linia/tf/dev", Value: "value"})
		}, "/linia/tf/dev"},
		{"aws_wafv2_web_acl", func(_ context.Context, p *testPorts) {
			p.discovery.WebACLs = []awsapi.WebACL{{ID: "acl1", Name: "site", ARN: "arn:acl", Scope: "REGIONAL"}}
		}, "acl1/site/REGIONAL"},
		{"aws_wafv2_web_acl_association", func(_ context.Context, p *testPorts) {
			p.discovery.WebACLs = []awsapi.WebACL{{ID: "acl1", Name: "site", ARN: "arn:acl", Scope: "REGIONAL"}}
			p.discovery.WebACLResources = map[string][]string{"arn:acl": {"arn:resource"}}
		}, "arn:acl/arn:resource"},
	}
}

// discoveryCases is the proof that every supported type of the issue table has
// a working discovery adapter, ordered by service group.
func discoveryCases() []discoveryCase {
	cases := s3DiscoveryCases()
	cases = append(cases, edgeDiscoveryCases()...)
	cases = append(cases, opsDiscoveryCases()...)
	cases = append(cases, lambdaDiscoveryCases()...)
	cases = append(cases, apiGatewayDiscoveryCases()...)
	cases = append(cases, messagingDiscoveryCases()...)
	cases = append(cases, dataDiscoveryCases()...)
	return cases
}

func TestEverySupportedTypeHasAWorkingDiscoveryAdapter(t *testing.T) {
	cases := discoveryCases()
	covered := make([]string, 0, len(cases))
	for _, tc := range cases {
		covered = append(covered, tc.typeName)
	}
	if !sameSet(covered, importer.SupportedTypes()) {
		t.Fatalf("discovery test covers %v, want the supported types %v", covered, importer.SupportedTypes())
	}
	for _, tc := range cases {
		t.Run(tc.typeName, func(t *testing.T) {
			ctx := context.Background()
			ports := newTestPorts()
			tc.seed(ctx, ports)
			ports.resetCalls()

			live, errs := importer.Discover(ctx, ports.ports(), []string{tc.typeName})
			if len(errs) != 0 {
				t.Fatalf("Discover errors = %+v, want none", errs)
			}
			matches := liveOfType(live, tc.typeName)
			if len(matches) != 1 {
				t.Fatalf("Discover returned %d %s resources, want 1 (%+v)", len(matches), tc.typeName, live)
			}
			if matches[0].Identity != tc.wantIdentity {
				t.Errorf("identity = %q, want %q", matches[0].Identity, tc.wantIdentity)
			}
			if mutating := ports.mutatingCalls(); len(mutating) != 0 {
				t.Errorf("discovery issued mutating calls: %v", mutating)
			}
		})
	}
}

func TestDiscoverRunsOnlyForDeclaredTypes(t *testing.T) {
	ctx := context.Background()
	ports := newTestPorts()
	seedBucket(ports.bucket)
	ports.discovery.LogGroups = []string{"/aws/lambda/fn"}

	if _, errs := importer.Discover(ctx, ports.ports(), []string{"aws_s3_bucket"}); len(errs) != 0 {
		t.Fatalf("Discover errors = %+v, want none", errs)
	}
	for _, call := range ports.discovery.Calls {
		t.Errorf("discovery called %s for a type the repository does not declare", call)
	}
	if !slices.Contains(ports.bucket.Calls, "ListBuckets") {
		t.Errorf("Bucket calls = %v, want ListBuckets for the declared bucket", ports.bucket.Calls)
	}
}

func TestDiscoverWithoutDeclaredTypesIssuesNoCall(t *testing.T) {
	ports := newTestPorts()
	live, errs := importer.Discover(context.Background(), ports.ports(), nil)
	if len(live) != 0 || len(errs) != 0 {
		t.Fatalf("Discover with no declared types = %+v, %+v; want nothing", live, errs)
	}
	if total := len(ports.bucket.Calls) + len(ports.discovery.Calls) + len(ports.kms.Calls) +
		len(ports.iam.Calls) + len(ports.dynamo.Calls) + len(ports.ssm.Calls) + len(ports.secrets.Calls); total != 0 {
		t.Errorf("Discover with no declared types issued %d AWS call(s)", total)
	}
}

func TestDiscoverReportsAFailingServiceWithoutStoppingTheRest(t *testing.T) {
	ctx := context.Background()
	ports := newTestPorts()
	ports.iam.SetError("ListRoles", awsapi.ErrAccessDenied)
	ports.iam.SeedRole(awsapi.Role{Name: "tofuops-plan"})
	seedBucket(ports.bucket)

	live, errs := importer.Discover(ctx, ports.ports(), []string{"aws_iam_role", "aws_s3_bucket"})
	if len(errs) != 1 {
		t.Fatalf("Discover errors = %+v, want one IAM failure", errs)
	}
	if errs[0].Service != importer.ServiceIAM || errs[0].Action != "ListRoles" {
		t.Errorf("error = %+v, want service iam and action ListRoles", errs[0])
	}
	if len(liveOfType(live, "aws_s3_bucket")) != 1 {
		t.Errorf("the S3 discovery did not run after the IAM failure: %+v", live)
	}
	if len(liveOfType(live, "aws_iam_role")) != 0 {
		t.Errorf("the failed IAM discovery still produced resources: %+v", live)
	}
}

func TestDiscoverSkipsS3BucketConfigurationsThatDoNotExist(t *testing.T) {
	ctx := context.Background()
	ports := newTestPorts()
	seedBucket(ports.bucket)

	live, errs := importer.Discover(ctx, ports.ports(), []string{
		"aws_s3_bucket", "aws_s3_bucket_policy", "aws_s3_bucket_website_configuration",
	})
	if len(errs) != 0 {
		t.Fatalf("Discover errors = %+v, want none", errs)
	}
	if len(liveOfType(live, "aws_s3_bucket")) != 1 {
		t.Errorf("the bucket itself was not discovered: %+v", live)
	}
	if len(liveOfType(live, "aws_s3_bucket_policy")) != 0 {
		t.Errorf("a bucket without a policy still produced aws_s3_bucket_policy: %+v", live)
	}
	if len(liveOfType(live, "aws_s3_bucket_website_configuration")) != 0 {
		t.Errorf("a bucket without a website configuration still produced one: %+v", live)
	}
}
