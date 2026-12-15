package fakes_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
)

// discoveryCall is one scripted DiscoveryAPI call.
type discoveryCall = struct {
	method string
	run    func(fake *fakes.FakeDiscovery) error
}

// discoveryCalls exercises every DiscoveryAPI method once against seeded data.
func discoveryCalls() []discoveryCall {
	ctx := context.Background()
	return []discoveryCall{
		{"ListHostedZones", func(f *fakes.FakeDiscovery) error { _, err := f.ListHostedZones(ctx); return err }},
		{"ListResourceRecordSets", func(f *fakes.FakeDiscovery) error {
			_, err := f.ListResourceRecordSets(ctx, "Z1")
			return err
		}},
		{"ListCertificates", func(f *fakes.FakeDiscovery) error { _, err := f.ListCertificates(ctx); return err }},
		{"ListDistributions", func(f *fakes.FakeDiscovery) error { _, err := f.ListDistributions(ctx); return err }},
		{"ListCloudFrontFunctions", func(f *fakes.FakeDiscovery) error {
			_, err := f.ListCloudFrontFunctions(ctx)
			return err
		}},
		{"ListOriginAccessIdentities", func(f *fakes.FakeDiscovery) error {
			_, err := f.ListOriginAccessIdentities(ctx)
			return err
		}},
		{"ListOriginAccessControls", func(f *fakes.FakeDiscovery) error {
			_, err := f.ListOriginAccessControls(ctx)
			return err
		}},
		{"ListCachePolicies", func(f *fakes.FakeDiscovery) error { _, err := f.ListCachePolicies(ctx); return err }},
		{"DescribeLogGroups", func(f *fakes.FakeDiscovery) error { _, err := f.DescribeLogGroups(ctx); return err }},
		{"DescribeMetricFilters", func(f *fakes.FakeDiscovery) error {
			_, err := f.DescribeMetricFilters(ctx, "/aws/lambda/fn")
			return err
		}},
		{"DescribeResourcePolicies", func(f *fakes.FakeDiscovery) error {
			_, err := f.DescribeResourcePolicies(ctx)
			return err
		}},
		{"DescribeAlarms", func(f *fakes.FakeDiscovery) error { _, err := f.DescribeAlarms(ctx); return err }},
		{"ListLambdaFunctions", func(f *fakes.FakeDiscovery) error { _, err := f.ListLambdaFunctions(ctx); return err }},
		{"ListFunctionPolicyStatements", func(f *fakes.FakeDiscovery) error {
			_, err := f.ListFunctionPolicyStatements(ctx, "fn")
			return err
		}},
		{"ListEventSourceMappings", func(f *fakes.FakeDiscovery) error {
			_, err := f.ListEventSourceMappings(ctx)
			return err
		}},
		{"ListAPIs", func(f *fakes.FakeDiscovery) error { _, err := f.ListAPIs(ctx); return err }},
		{"ListStages", func(f *fakes.FakeDiscovery) error { _, err := f.ListStages(ctx, "api1"); return err }},
		{"ListRoutes", func(f *fakes.FakeDiscovery) error { _, err := f.ListRoutes(ctx, "api1"); return err }},
		{"ListIntegrations", func(f *fakes.FakeDiscovery) error { _, err := f.ListIntegrations(ctx, "api1"); return err }},
		{"ListAuthorizers", func(f *fakes.FakeDiscovery) error { _, err := f.ListAuthorizers(ctx, "api1"); return err }},
		{"ListRouteResponses", func(f *fakes.FakeDiscovery) error {
			_, err := f.ListRouteResponses(ctx, "api1", "r1")
			return err
		}},
		{"ListQueues", func(f *fakes.FakeDiscovery) error { _, err := f.ListQueues(ctx); return err }},
		{"GetQueuePolicy", func(f *fakes.FakeDiscovery) error { _, err := f.GetQueuePolicy(ctx, "https://q"); return err }},
		{"ListTopics", func(f *fakes.FakeDiscovery) error { _, err := f.ListTopics(ctx); return err }},
		{"GetTopicPolicy", func(f *fakes.FakeDiscovery) error { _, err := f.GetTopicPolicy(ctx, "arn:t"); return err }},
		{"ListRepositories", func(f *fakes.FakeDiscovery) error { _, err := f.ListRepositories(ctx); return err }},
		{"GetRepositoryPolicy", func(f *fakes.FakeDiscovery) error {
			_, err := f.GetRepositoryPolicy(ctx, "repo")
			return err
		}},
		{"GetLifecyclePolicy", func(f *fakes.FakeDiscovery) error {
			_, err := f.GetLifecyclePolicy(ctx, "repo")
			return err
		}},
		{"ListWebACLs", func(f *fakes.FakeDiscovery) error { _, err := f.ListWebACLs(ctx, "REGIONAL"); return err }},
		{"ListResourcesForWebACL", func(f *fakes.FakeDiscovery) error {
			_, err := f.ListResourcesForWebACL(ctx, "arn:acl")
			return err
		}},
	}
}

// seededDiscovery returns a FakeDiscovery with one entry for every list.
func seededDiscovery() *fakes.FakeDiscovery {
	return &fakes.FakeDiscovery{
		HostedZones:            []awsapi.HostedZone{{ID: "Z1", Name: "example.com."}},
		RecordSets:             map[string][]awsapi.RecordSet{"Z1": {{ZoneID: "Z1", Name: "www.example.com.", Type: "A"}}},
		Certificates:           []awsapi.Certificate{{ARN: "arn:cert", DomainName: "example.com"}},
		Distributions:          []awsapi.Distribution{{ID: "E1", Comment: "site"}},
		CloudFrontFunctions:    []string{"rewrite"},
		OriginAccessIdentities: []string{"E2"},
		OriginAccessControls:   []awsapi.NamedID{{ID: "E3", Name: "site"}},
		CachePolicies:          []awsapi.NamedID{{ID: "cp1", Name: "managed"}},
		LogGroups:              []string{"/aws/lambda/fn"},
		MetricFilters:          map[string][]string{"/aws/lambda/fn": {"errors"}},
		LogResourcePolicies:    []string{"policy"},
		Alarms:                 []string{"high-errors"},
		Functions:              []awsapi.Function{{Name: "fn"}},
		FunctionPolicies:       map[string][]string{"fn": {"AllowInvoke"}},
		EventSourceMappings:    []string{"uuid-1"},
		APIs:                   []awsapi.NamedID{{ID: "api1", Name: "site"}},
		Stages:                 map[string][]awsapi.Stage{"api1": {{APIID: "api1", Name: "$default"}}},
		Routes:                 map[string][]awsapi.Route{"api1": {{APIID: "api1", ID: "r1", Key: "GET /"}}},
		Integrations:           map[string][]awsapi.NamedID{"api1": {{ID: "i1", Name: "AWS_PROXY"}}},
		Authorizers:            map[string][]awsapi.NamedID{"api1": {{ID: "a1", Name: "jwt"}}},
		RouteResponses:         map[string][]string{"api1/r1": {"res1"}},
		Queues:                 []string{"https://q"},
		QueuePolicies:          map[string]string{"https://q": "{}"},
		Topics:                 []string{"arn:t"},
		TopicPolicies:          map[string]string{"arn:t": "{}"},
		Repositories:           []string{"repo"},
		RepositoryPolicies:     map[string]string{"repo": "{}"},
		LifecyclePolicies:      map[string]string{"repo": "{}"},
		WebACLs:                []awsapi.WebACL{{ID: "acl1", Name: "site", ARN: "arn:acl", Scope: "REGIONAL"}},
		WebACLResources:        map[string][]string{"arn:acl": {"arn:resource"}},
	}
}

func TestFakeDiscoveryRecordsEveryReadCall(t *testing.T) {
	calls := discoveryCalls()
	if len(calls) != 30 {
		t.Fatalf("the recorder test covers %d methods, want the 30 of DiscoveryAPI", len(calls))
	}
	for _, call := range calls {
		fake := seededDiscovery()
		if err := call.run(fake); err != nil {
			t.Errorf("%s: %v, want no error on seeded data", call.method, err)
		}
		if len(fake.Calls) != 1 {
			t.Errorf("%s recorded %v, want exactly one call", call.method, fake.Calls)
		}
		if len(fake.MutatingCalls()) != 0 {
			t.Errorf("%s recorded a mutating call: %v", call.method, fake.MutatingCalls())
		}
	}
}

func TestFakeDiscoveryInjectsErrorsPerMethod(t *testing.T) {
	for _, call := range discoveryCalls() {
		if call.method == "ListWebACLs" {
			// The scope filter is exercised with its own call below.
			continue
		}
		fake := seededDiscovery()
		fake.SetError(call.method, awsapi.ErrAccessDenied)
		if err := call.run(fake); !errors.Is(err, awsapi.ErrAccessDenied) {
			t.Errorf("%s with an injected error = %v, want ErrAccessDenied", call.method, err)
		}
	}
	fake := seededDiscovery()
	fake.SetError("ListWebACLs", awsapi.ErrAccessDenied)
	if _, err := fake.ListWebACLs(context.Background(), "REGIONAL"); !errors.Is(err, awsapi.ErrAccessDenied) {
		t.Errorf("ListWebACLs with an injected error = %v, want ErrAccessDenied", err)
	}
}

func TestFakeDiscoveryReturnsSeededIdentities(t *testing.T) {
	ctx := context.Background()
	fake := seededDiscovery()

	zones, err := fake.ListHostedZones(ctx)
	if err != nil || len(zones) != 1 || zones[0].ID != "Z1" {
		t.Errorf("ListHostedZones = %+v, %v; want the seeded zone", zones, err)
	}
	if sets, setErr := fake.ListResourceRecordSets(ctx, "Z1"); setErr != nil || sets[0].Type != "A" {
		t.Errorf("ListResourceRecordSets = %+v, %v; want the seeded record set", sets, setErr)
	}
	if regions, aclErr := fake.ListWebACLs(ctx, "CLOUDFRONT"); aclErr != nil || len(regions) != 0 {
		t.Errorf("ListWebACLs(CLOUDFRONT) = %+v, %v; want no regional ACL leaked into another scope", regions, aclErr)
	}
	if policy, policyErr := fake.GetQueuePolicy(ctx, "https://missing"); !errors.Is(policyErr, awsapi.ErrNotFound) || policy != "" {
		t.Errorf("GetQueuePolicy on an unseeded queue = %q, %v; want ErrNotFound", policy, policyErr)
	}
	if ids, stageErr := fake.ListStages(ctx, "api1"); stageErr != nil || ids[0].Name != "$default" {
		t.Errorf("ListStages = %+v, %v; want the seeded stage", ids, stageErr)
	}
}

func TestFakeBucketSeedsOptionalConfigurations(t *testing.T) {
	ctx := context.Background()
	fake := &fakes.FakeBucket{}
	fake.SeedBucket("www.example.com", "us-east-1")
	fake.SeedBucketFeature("www.example.com", fakes.BucketLogging)

	names, err := fake.ListBuckets(ctx)
	if err != nil || !slices.Equal(names, []string{"www.example.com"}) {
		t.Fatalf("ListBuckets = %v, %v; want the seeded bucket", names, err)
	}
	present, err := fake.GetBucketLogging(ctx, "www.example.com")
	if err != nil || !present {
		t.Errorf("GetBucketLogging = %v, %v; want true", present, err)
	}
	absent, err := fake.GetBucketWebsite(ctx, "www.example.com")
	if err != nil || absent {
		t.Errorf("GetBucketWebsite = %v, %v; want false for an unseeded configuration", absent, err)
	}
	if _, missingErr := fake.GetBucketWebsite(ctx, "missing"); !errors.Is(missingErr, awsapi.ErrNotFound) {
		t.Errorf("GetBucketWebsite on a missing bucket = %v, want ErrNotFound", missingErr)
	}
}

func TestFakeDiscoveryServicesExposeKMSInventory(t *testing.T) {
	ctx := context.Background()

	kmsFake := &fakes.FakeKMS{}
	key, err := kmsFake.CreateKey(ctx, "state", awsapi.KeySpecSymmetricDefault, nil)
	if err != nil {
		t.Fatalf("CreateKey: %v", err)
	}
	if aliasErr := kmsFake.PutAlias(ctx, "alias/state", key.KeyID); aliasErr != nil {
		t.Fatalf("PutAlias: %v", aliasErr)
	}
	aliases, err := kmsFake.ListAliases(ctx)
	if err != nil || len(aliases) != 1 || aliases[0].Name != "alias/state" {
		t.Errorf("ListAliases = %+v, %v; want the created alias", aliases, err)
	}
}

func TestFakeDiscoveryServicesExposeIAMInventory(t *testing.T) {
	ctx := context.Background()
	iamFake := &fakes.FakeIAM{}
	iamFake.SeedRole(awsapi.Role{Name: "tofuops-plan"})
	iamFake.SeedManagedPolicy("arn:aws:iam::111122223333:policy/site-policy", "{}")
	iamFake.SeedInstanceProfile("site-profile")
	if roles, roleErr := iamFake.ListRoles(ctx); roleErr != nil || len(roles) != 1 || roles[0].Name != "tofuops-plan" {
		t.Errorf("ListRoles = %+v, %v; want the seeded role", roles, roleErr)
	}
	if policies, policyErr := iamFake.ListPolicies(ctx); policyErr != nil || len(policies) != 1 || policies[0].Name != "site-policy" {
		t.Errorf("ListPolicies = %+v, %v; want the seeded policy with its name", policies, policyErr)
	}
	if profiles, profileErr := iamFake.ListInstanceProfiles(ctx); profileErr != nil || !slices.Equal(profiles, []string{"site-profile"}) {
		t.Errorf("ListInstanceProfiles = %v, %v; want the seeded profile", profiles, profileErr)
	}
}

func TestFakeDiscoveryServicesExposeTableParameterAndSecretInventory(t *testing.T) {
	ctx := context.Background()

	dynamoFake := &fakes.FakeDynamo{}
	dynamoFake.SeedTable(awsapi.Table{Name: "site-table"})
	if tables, tableErr := dynamoFake.ListTables(ctx); tableErr != nil || !slices.Equal(tables, []string{"site-table"}) {
		t.Errorf("ListTables = %v, %v; want the seeded table", tables, tableErr)
	}

	ssmFake := &fakes.FakeSSM{}
	ssmFake.SeedParameter(awsapi.Parameter{Name: "/linia/tf/dev"})
	if parameters, paramErr := ssmFake.DescribeParameters(ctx); paramErr != nil || !slices.Equal(parameters, []string{"/linia/tf/dev"}) {
		t.Errorf("DescribeParameters = %v, %v; want the seeded parameter", parameters, paramErr)
	}

	smFake := &fakes.FakeSecretsManager{Account: "111122223333", Region: "us-east-1"}
	smFake.SeedSecret("linia/app", "value")
	if secrets, secretErr := smFake.ListSecrets(ctx); secretErr != nil || len(secrets) != 1 || secrets[0].Name != "linia/app" {
		t.Errorf("ListSecrets = %+v, %v; want the seeded secret metadata", secrets, secretErr)
	}
}
