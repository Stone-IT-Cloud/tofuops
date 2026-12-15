package awsapi

import "context"

// DiscoveryAPI is the read-only port over the AWS services the import audit
// inventories. Every method only lists or describes: it never creates, updates
// or deletes anything, and every list is returned sorted so two runs of the
// same inventory compare byte for byte. Failures use the shared sentinels.
type DiscoveryAPI interface {
	// Route 53.
	//
	// ListHostedZones returns every hosted zone with its name.
	ListHostedZones(ctx context.Context) ([]HostedZone, error)
	// ListResourceRecordSets returns every record set of the zone.
	ListResourceRecordSets(ctx context.Context, zoneID string) ([]RecordSet, error)

	// ACM.
	//
	// ListCertificates returns every certificate of the region.
	ListCertificates(ctx context.Context) ([]Certificate, error)

	// CloudFront.
	//
	// ListDistributions returns every distribution.
	ListDistributions(ctx context.Context) ([]Distribution, error)
	// ListCloudFrontFunctions returns the sorted names of every function.
	ListCloudFrontFunctions(ctx context.Context) ([]string, error)
	// ListOriginAccessIdentities returns the sorted ids of every origin access
	// identity.
	ListOriginAccessIdentities(ctx context.Context) ([]string, error)
	// ListOriginAccessControls returns every origin access control.
	ListOriginAccessControls(ctx context.Context) ([]NamedID, error)
	// ListCachePolicies returns every cache policy.
	ListCachePolicies(ctx context.Context) ([]NamedID, error)

	// CloudWatch Logs and CloudWatch.
	//
	// DescribeLogGroups returns the sorted names of every log group.
	DescribeLogGroups(ctx context.Context) ([]string, error)
	// DescribeMetricFilters returns the sorted names of the metric filters of
	// one log group.
	DescribeMetricFilters(ctx context.Context, logGroup string) ([]string, error)
	// DescribeResourcePolicies returns the sorted names of every resource
	// policy of the account and region.
	DescribeResourcePolicies(ctx context.Context) ([]string, error)
	// DescribeAlarms returns the sorted names of every metric alarm.
	DescribeAlarms(ctx context.Context) ([]string, error)

	// Lambda.
	//
	// ListLambdaFunctions returns every lambda function.
	ListLambdaFunctions(ctx context.Context) ([]Function, error)
	// ListFunctionPolicyStatements returns the sorted statement ids of the
	// resource policy of a function, or nil when the function has none.
	ListFunctionPolicyStatements(ctx context.Context, functionName string) ([]string, error)
	// ListEventSourceMappings returns the sorted UUIDs of every event source
	// mapping.
	ListEventSourceMappings(ctx context.Context) ([]string, error)

	// API Gateway v2.
	//
	// ListAPIs returns the id and name of every HTTP and WebSocket API.
	ListAPIs(ctx context.Context) ([]NamedID, error)
	// ListStages returns every stage of one API.
	ListStages(ctx context.Context, apiID string) ([]Stage, error)
	// ListRoutes returns every route of one API.
	ListRoutes(ctx context.Context, apiID string) ([]Route, error)
	// ListIntegrations returns the id and name of every integration of one API.
	ListIntegrations(ctx context.Context, apiID string) ([]NamedID, error)
	// ListAuthorizers returns the id and name of every authorizer of one API.
	ListAuthorizers(ctx context.Context, apiID string) ([]NamedID, error)
	// ListRouteResponses returns the sorted response ids of one route.
	ListRouteResponses(ctx context.Context, apiID, routeID string) ([]string, error)

	// SQS and SNS.
	//
	// ListQueues returns the sorted URLs of every queue.
	ListQueues(ctx context.Context) ([]string, error)
	// GetQueuePolicy returns the policy document of a queue, or ErrNotFound
	// when the queue has none.
	GetQueuePolicy(ctx context.Context, queueURL string) (string, error)
	// ListTopics returns the sorted ARNs of every topic.
	ListTopics(ctx context.Context) ([]string, error)
	// GetTopicPolicy returns the policy document of a topic, or ErrNotFound
	// when the topic has none.
	GetTopicPolicy(ctx context.Context, topicARN string) (string, error)

	// ECR.
	//
	// ListRepositories returns the sorted names of every repository.
	ListRepositories(ctx context.Context) ([]string, error)
	// GetRepositoryPolicy returns the policy document of a repository, or
	// ErrNotFound when it has none.
	GetRepositoryPolicy(ctx context.Context, repository string) (string, error)
	// GetLifecyclePolicy returns the lifecycle policy of a repository, or
	// ErrNotFound when it has none.
	GetLifecyclePolicy(ctx context.Context, repository string) (string, error)

	// WAFv2.
	//
	// ListWebACLs returns every web ACL of one scope ("REGIONAL" or
	// "CLOUDFRONT").
	ListWebACLs(ctx context.Context, scope string) ([]WebACL, error)
	// ListResourcesForWebACL returns the sorted ARNs of the resources a web ACL
	// is associated with.
	ListResourcesForWebACL(ctx context.Context, webACLARN string) ([]string, error)
}
