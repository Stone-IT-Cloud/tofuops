package fakes

import (
	"context"
	"slices"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
)

// BucketFeature names one optional S3 configuration a test can seed on a fake
// bucket, so the discovery adapter of the matching aws_s3_bucket_* type reports
// it as present.
type BucketFeature string

// Optional S3 configurations the discovery adapter checks.
const (
	BucketLogging     BucketFeature = "logging"
	BucketACL         BucketFeature = "acl"
	BucketWebsite     BucketFeature = "website"
	BucketCORS        BucketFeature = "cors"
	BucketObjectLock  BucketFeature = "object-lock"
	BucketReplication BucketFeature = "replication"
)

// SeedBucketFeature records that bucket has the named optional configuration,
// creating the bucket when it is missing.
func (f *FakeBucket) SeedBucketFeature(bucket string, feature BucketFeature) {
	f.seed(bucket)
	if f.features == nil {
		f.features = map[string]map[BucketFeature]bool{}
	}
	if f.features[bucket] == nil {
		f.features[bucket] = map[BucketFeature]bool{}
	}
	f.features[bucket][feature] = true
}

// hasFeature records a configuration read and reports whether the feature was
// seeded.
func (f *FakeBucket) hasFeature(method, bucket string, feature BucketFeature) (bool, error) {
	f.Record(method, bucket)
	if err := f.injected(method); err != nil {
		return false, err
	}
	if _, err := f.bucket(bucket); err != nil {
		return false, err
	}
	return f.features[bucket][feature], nil
}

// ListBuckets returns the sorted names of every seeded bucket.
func (f *FakeBucket) ListBuckets(ctx context.Context) ([]string, error) {
	f.Record("ListBuckets")
	if err := f.injected("ListBuckets"); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(f.buckets))
	for name := range f.buckets {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, nil
}

// GetBucketLogging reports whether logging is configured.
func (f *FakeBucket) GetBucketLogging(ctx context.Context, bucket string) (bool, error) {
	return f.hasFeature("GetBucketLogging", bucket, BucketLogging)
}

// GetBucketACL reports whether the bucket ACL is readable.
func (f *FakeBucket) GetBucketACL(ctx context.Context, bucket string) (bool, error) {
	return f.hasFeature("GetBucketACL", bucket, BucketACL)
}

// GetBucketWebsite reports whether a website configuration exists.
func (f *FakeBucket) GetBucketWebsite(ctx context.Context, bucket string) (bool, error) {
	return f.hasFeature("GetBucketWebsite", bucket, BucketWebsite)
}

// GetBucketCORS reports whether a CORS configuration exists.
func (f *FakeBucket) GetBucketCORS(ctx context.Context, bucket string) (bool, error) {
	return f.hasFeature("GetBucketCORS", bucket, BucketCORS)
}

// GetBucketObjectLock reports whether an object lock configuration exists.
func (f *FakeBucket) GetBucketObjectLock(ctx context.Context, bucket string) (bool, error) {
	return f.hasFeature("GetBucketObjectLock", bucket, BucketObjectLock)
}

// GetBucketReplication reports whether a replication configuration exists.
func (f *FakeBucket) GetBucketReplication(ctx context.Context, bucket string) (bool, error) {
	return f.hasFeature("GetBucketReplication", bucket, BucketReplication)
}

// ListAliases returns every seeded alias ordered by name.
func (f *FakeKMS) ListAliases(ctx context.Context) ([]awsapi.Alias, error) {
	f.Record("ListAliases")
	if err := f.injected("ListAliases"); err != nil {
		return nil, err
	}
	aliases := make([]awsapi.Alias, 0, len(f.aliases))
	for name, keyID := range f.aliases {
		aliases = append(aliases, awsapi.Alias{Name: name, TargetKeyID: keyID})
	}
	slices.SortFunc(aliases, func(a, b awsapi.Alias) int { return strings.Compare(a.Name, b.Name) })
	return aliases, nil
}

// SeedInstanceProfile registers an instance profile without recording a call.
func (f *FakeIAM) SeedInstanceProfile(name string) {
	f.ensure()
	if !slices.Contains(f.instanceProfiles, name) {
		f.instanceProfiles = append(f.instanceProfiles, name)
	}
}

// ListRoles returns every seeded role ordered by name.
func (f *FakeIAM) ListRoles(ctx context.Context) ([]awsapi.Role, error) {
	f.Record("ListRoles")
	if err := f.injected("ListRoles"); err != nil {
		return nil, err
	}
	roles := make([]awsapi.Role, 0, len(f.roles))
	for _, stored := range f.roles {
		roles = append(roles, stored.role)
	}
	slices.SortFunc(roles, func(a, b awsapi.Role) int { return strings.Compare(a.Name, b.Name) })
	return roles, nil
}

// ListPolicies returns every seeded managed policy with the name its ARN
// carries, ordered by ARN.
func (f *FakeIAM) ListPolicies(ctx context.Context) ([]awsapi.ManagedPolicy, error) {
	f.Record("ListPolicies")
	if err := f.injected("ListPolicies"); err != nil {
		return nil, err
	}
	policies := make([]awsapi.ManagedPolicy, 0, len(f.policies))
	for arn := range f.policies {
		_, name, _ := strings.Cut(arn, ":policy/")
		policies = append(policies, awsapi.ManagedPolicy{ARN: arn, Name: name})
	}
	slices.SortFunc(policies, func(a, b awsapi.ManagedPolicy) int { return strings.Compare(a.ARN, b.ARN) })
	return policies, nil
}

// ListInstanceProfiles returns the sorted names of every seeded instance
// profile.
func (f *FakeIAM) ListInstanceProfiles(ctx context.Context) ([]string, error) {
	f.Record("ListInstanceProfiles")
	if err := f.injected("ListInstanceProfiles"); err != nil {
		return nil, err
	}
	names := slices.Clone(f.instanceProfiles)
	slices.Sort(names)
	return names, nil
}

// ListTables returns the sorted names of every seeded table.
func (f *FakeDynamo) ListTables(ctx context.Context) ([]string, error) {
	f.Record("ListTables")
	if err := f.injected("ListTables"); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(f.tables))
	for name := range f.tables {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, nil
}

// DescribeParameters returns the sorted names of every seeded parameter, never
// a value.
func (f *FakeSSM) DescribeParameters(ctx context.Context) ([]string, error) {
	f.Record("DescribeParameters")
	if err := f.injected("DescribeParameters"); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(f.parameters))
	for name := range f.parameters {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, nil
}

// ListSecrets returns the metadata of every seeded secret, never a value.
func (f *FakeSecretsManager) ListSecrets(ctx context.Context) ([]awsapi.Secret, error) {
	f.Record("ListSecrets")
	if err := f.injected("ListSecrets"); err != nil {
		return nil, err
	}
	secrets := make([]awsapi.Secret, 0, len(f.secrets))
	for _, stored := range f.secrets {
		secrets = append(secrets, stored.meta)
	}
	slices.SortFunc(secrets, func(a, b awsapi.Secret) int { return strings.Compare(a.ARN, b.ARN) })
	return secrets, nil
}

// FakeDiscovery is an in-memory DiscoveryAPI. Every list is seeded by assigning
// its exported slice or map field, and every call is recorded so a test can
// prove the import audit only reads.
type FakeDiscovery struct {
	Recorder
	ErrorInjector
	HostedZones            []awsapi.HostedZone
	RecordSets             map[string][]awsapi.RecordSet
	Certificates           []awsapi.Certificate
	Distributions          []awsapi.Distribution
	CloudFrontFunctions    []string
	OriginAccessIdentities []string
	OriginAccessControls   []awsapi.NamedID
	CachePolicies          []awsapi.NamedID
	LogGroups              []string
	MetricFilters          map[string][]string
	LogResourcePolicies    []string
	Alarms                 []string
	Functions              []awsapi.Function
	FunctionPolicies       map[string][]string
	EventSourceMappings    []string
	APIs                   []awsapi.NamedID
	Stages                 map[string][]awsapi.Stage
	Routes                 map[string][]awsapi.Route
	Integrations           map[string][]awsapi.NamedID
	Authorizers            map[string][]awsapi.NamedID
	RouteResponses         map[string][]string
	Queues                 []string
	QueuePolicies          map[string]string
	Topics                 []string
	TopicPolicies          map[string]string
	Repositories           []string
	RepositoryPolicies     map[string]string
	LifecyclePolicies      map[string]string
	WebACLs                []awsapi.WebACL
	WebACLResources        map[string][]string
}

// call records one read call and returns the injected failure, if any.
func (f *FakeDiscovery) call(method string, targets ...string) error {
	f.Record(method, targets...)
	return f.injected(method)
}

// ListHostedZones returns the seeded hosted zones.
func (f *FakeDiscovery) ListHostedZones(ctx context.Context) ([]awsapi.HostedZone, error) {
	if err := f.call("ListHostedZones"); err != nil {
		return nil, err
	}
	return slices.Clone(f.HostedZones), nil
}

// ListResourceRecordSets returns the seeded record sets of the zone.
func (f *FakeDiscovery) ListResourceRecordSets(ctx context.Context, zoneID string) ([]awsapi.RecordSet, error) {
	if err := f.call("ListResourceRecordSets", zoneID); err != nil {
		return nil, err
	}
	return slices.Clone(f.RecordSets[zoneID]), nil
}

// ListCertificates returns the seeded certificates.
func (f *FakeDiscovery) ListCertificates(ctx context.Context) ([]awsapi.Certificate, error) {
	if err := f.call("ListCertificates"); err != nil {
		return nil, err
	}
	return slices.Clone(f.Certificates), nil
}

// ListDistributions returns the seeded CloudFront distributions.
func (f *FakeDiscovery) ListDistributions(ctx context.Context) ([]awsapi.Distribution, error) {
	if err := f.call("ListDistributions"); err != nil {
		return nil, err
	}
	return slices.Clone(f.Distributions), nil
}

// ListCloudFrontFunctions returns the seeded CloudFront function names.
func (f *FakeDiscovery) ListCloudFrontFunctions(ctx context.Context) ([]string, error) {
	if err := f.call("ListCloudFrontFunctions"); err != nil {
		return nil, err
	}
	return slices.Clone(f.CloudFrontFunctions), nil
}

// ListOriginAccessIdentities returns the seeded origin access identity ids.
func (f *FakeDiscovery) ListOriginAccessIdentities(ctx context.Context) ([]string, error) {
	if err := f.call("ListOriginAccessIdentities"); err != nil {
		return nil, err
	}
	return slices.Clone(f.OriginAccessIdentities), nil
}

// ListOriginAccessControls returns the seeded origin access controls.
func (f *FakeDiscovery) ListOriginAccessControls(ctx context.Context) ([]awsapi.NamedID, error) {
	if err := f.call("ListOriginAccessControls"); err != nil {
		return nil, err
	}
	return slices.Clone(f.OriginAccessControls), nil
}

// ListCachePolicies returns the seeded cache policies.
func (f *FakeDiscovery) ListCachePolicies(ctx context.Context) ([]awsapi.NamedID, error) {
	if err := f.call("ListCachePolicies"); err != nil {
		return nil, err
	}
	return slices.Clone(f.CachePolicies), nil
}

// DescribeLogGroups returns the seeded log group names.
func (f *FakeDiscovery) DescribeLogGroups(ctx context.Context) ([]string, error) {
	if err := f.call("DescribeLogGroups"); err != nil {
		return nil, err
	}
	return slices.Clone(f.LogGroups), nil
}

// DescribeMetricFilters returns the seeded metric filter names of the group.
func (f *FakeDiscovery) DescribeMetricFilters(ctx context.Context, logGroup string) ([]string, error) {
	if err := f.call("DescribeMetricFilters", logGroup); err != nil {
		return nil, err
	}
	return slices.Clone(f.MetricFilters[logGroup]), nil
}

// DescribeResourcePolicies returns the seeded log resource policy names.
func (f *FakeDiscovery) DescribeResourcePolicies(ctx context.Context) ([]string, error) {
	if err := f.call("DescribeResourcePolicies"); err != nil {
		return nil, err
	}
	return slices.Clone(f.LogResourcePolicies), nil
}

// DescribeAlarms returns the seeded metric alarm names.
func (f *FakeDiscovery) DescribeAlarms(ctx context.Context) ([]string, error) {
	if err := f.call("DescribeAlarms"); err != nil {
		return nil, err
	}
	return slices.Clone(f.Alarms), nil
}

// ListLambdaFunctions returns the seeded functions.
func (f *FakeDiscovery) ListLambdaFunctions(ctx context.Context) ([]awsapi.Function, error) {
	if err := f.call("ListLambdaFunctions"); err != nil {
		return nil, err
	}
	return slices.Clone(f.Functions), nil
}

// ListFunctionPolicyStatements returns the seeded statement ids of a function,
// or nil when it has no seeded policy.
func (f *FakeDiscovery) ListFunctionPolicyStatements(ctx context.Context, functionName string) ([]string, error) {
	if err := f.call("ListFunctionPolicyStatements", functionName); err != nil {
		return nil, err
	}
	return slices.Clone(f.FunctionPolicies[functionName]), nil
}

// ListEventSourceMappings returns the seeded event source mapping UUIDs.
func (f *FakeDiscovery) ListEventSourceMappings(ctx context.Context) ([]string, error) {
	if err := f.call("ListEventSourceMappings"); err != nil {
		return nil, err
	}
	return slices.Clone(f.EventSourceMappings), nil
}

// ListAPIs returns the seeded API Gateway v2 APIs.
func (f *FakeDiscovery) ListAPIs(ctx context.Context) ([]awsapi.NamedID, error) {
	if err := f.call("ListAPIs"); err != nil {
		return nil, err
	}
	return slices.Clone(f.APIs), nil
}

// ListStages returns the seeded stages of one API.
func (f *FakeDiscovery) ListStages(ctx context.Context, apiID string) ([]awsapi.Stage, error) {
	if err := f.call("ListStages", apiID); err != nil {
		return nil, err
	}
	return slices.Clone(f.Stages[apiID]), nil
}

// ListRoutes returns the seeded routes of one API.
func (f *FakeDiscovery) ListRoutes(ctx context.Context, apiID string) ([]awsapi.Route, error) {
	if err := f.call("ListRoutes", apiID); err != nil {
		return nil, err
	}
	return slices.Clone(f.Routes[apiID]), nil
}

// ListIntegrations returns the seeded integrations of one API.
func (f *FakeDiscovery) ListIntegrations(ctx context.Context, apiID string) ([]awsapi.NamedID, error) {
	if err := f.call("ListIntegrations", apiID); err != nil {
		return nil, err
	}
	return slices.Clone(f.Integrations[apiID]), nil
}

// ListAuthorizers returns the seeded authorizers of one API.
func (f *FakeDiscovery) ListAuthorizers(ctx context.Context, apiID string) ([]awsapi.NamedID, error) {
	if err := f.call("ListAuthorizers", apiID); err != nil {
		return nil, err
	}
	return slices.Clone(f.Authorizers[apiID]), nil
}

// ListRouteResponses returns the seeded response ids of one route.
func (f *FakeDiscovery) ListRouteResponses(ctx context.Context, apiID, routeID string) ([]string, error) {
	if err := f.call("ListRouteResponses", apiID, routeID); err != nil {
		return nil, err
	}
	return slices.Clone(f.RouteResponses[apiID+"/"+routeID]), nil
}

// ListQueues returns the seeded queue URLs.
func (f *FakeDiscovery) ListQueues(ctx context.Context) ([]string, error) {
	if err := f.call("ListQueues"); err != nil {
		return nil, err
	}
	return slices.Clone(f.Queues), nil
}

// GetQueuePolicy returns the seeded policy of a queue, or ErrNotFound when it
// has none.
func (f *FakeDiscovery) GetQueuePolicy(ctx context.Context, queueURL string) (string, error) {
	if err := f.call("GetQueuePolicy", queueURL); err != nil {
		return "", err
	}
	policy, ok := f.QueuePolicies[queueURL]
	if !ok {
		return "", awsapi.ErrNotFound
	}
	return policy, nil
}

// ListTopics returns the seeded topic ARNs.
func (f *FakeDiscovery) ListTopics(ctx context.Context) ([]string, error) {
	if err := f.call("ListTopics"); err != nil {
		return nil, err
	}
	return slices.Clone(f.Topics), nil
}

// GetTopicPolicy returns the seeded policy of a topic, or ErrNotFound when it
// has none.
func (f *FakeDiscovery) GetTopicPolicy(ctx context.Context, topicARN string) (string, error) {
	if err := f.call("GetTopicPolicy", topicARN); err != nil {
		return "", err
	}
	policy, ok := f.TopicPolicies[topicARN]
	if !ok {
		return "", awsapi.ErrNotFound
	}
	return policy, nil
}

// ListRepositories returns the seeded repository names.
func (f *FakeDiscovery) ListRepositories(ctx context.Context) ([]string, error) {
	if err := f.call("ListRepositories"); err != nil {
		return nil, err
	}
	return slices.Clone(f.Repositories), nil
}

// GetRepositoryPolicy returns the seeded repository policy, or ErrNotFound.
func (f *FakeDiscovery) GetRepositoryPolicy(ctx context.Context, repository string) (string, error) {
	if err := f.call("GetRepositoryPolicy", repository); err != nil {
		return "", err
	}
	policy, ok := f.RepositoryPolicies[repository]
	if !ok {
		return "", awsapi.ErrNotFound
	}
	return policy, nil
}

// GetLifecyclePolicy returns the seeded lifecycle policy, or ErrNotFound.
func (f *FakeDiscovery) GetLifecyclePolicy(ctx context.Context, repository string) (string, error) {
	if err := f.call("GetLifecyclePolicy", repository); err != nil {
		return "", err
	}
	policy, ok := f.LifecyclePolicies[repository]
	if !ok {
		return "", awsapi.ErrNotFound
	}
	return policy, nil
}

// ListWebACLs returns the seeded web ACLs of one scope.
func (f *FakeDiscovery) ListWebACLs(ctx context.Context, scope string) ([]awsapi.WebACL, error) {
	if err := f.call("ListWebACLs", scope); err != nil {
		return nil, err
	}
	out := make([]awsapi.WebACL, 0, len(f.WebACLs))
	for _, acl := range f.WebACLs {
		if acl.Scope == scope {
			out = append(out, acl)
		}
	}
	return out, nil
}

// ListResourcesForWebACL returns the seeded resource ARNs of a web ACL.
func (f *FakeDiscovery) ListResourcesForWebACL(ctx context.Context, webACLARN string) ([]string, error) {
	if err := f.call("ListResourcesForWebACL", webACLARN); err != nil {
		return nil, err
	}
	return slices.Clone(f.WebACLResources[webACLARN]), nil
}
