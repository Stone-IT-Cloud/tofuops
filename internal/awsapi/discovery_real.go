package awsapi

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"

	"github.com/aws/aws-sdk-go-v2/service/acm"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	"github.com/aws/aws-sdk-go-v2/service/cloudfront"
	cloudfronttypes "github.com/aws/aws-sdk-go-v2/service/cloudfront/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/route53"
	route53types "github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/wafv2"
	wafv2types "github.com/aws/aws-sdk-go-v2/service/wafv2/types"
)

// hostedZonePrefix is the path element Route 53 prepends to every zone ID.
const hostedZonePrefix = "/hostedzone/"

// presence maps a successful configuration read to true, a not-found answer to
// false and any other failure to the wrapped AWS error.
func presence(op, target string, err error) (bool, error) {
	if err == nil {
		return true, nil
	}
	if errors.Is(translateError(err), ErrNotFound) {
		return false, nil
	}
	return false, opError(op, target, err)
}

// ListBuckets returns the sorted names of every bucket of the account.
func (b *RealBucket) ListBuckets(ctx context.Context) ([]string, error) {
	out, err := b.client.ListBuckets(ctx, nil)
	if err != nil {
		return nil, opError("s3 ListBuckets", "", err)
	}
	names := make([]string, 0, len(out.Buckets))
	for _, bucket := range out.Buckets {
		names = append(names, aws.ToString(bucket.Name))
	}
	slices.Sort(names)
	return names, nil
}

// GetBucketLogging reports whether logging is configured.
func (b *RealBucket) GetBucketLogging(ctx context.Context, bucket string) (bool, error) {
	out, err := b.client.GetBucketLogging(ctx, &s3.GetBucketLoggingInput{Bucket: aws.String(bucket)})
	if err != nil {
		return presence("s3 GetBucketLogging", bucket, err)
	}
	return out.LoggingEnabled != nil, nil
}

// GetBucketACL reports whether the bucket ACL is readable.
func (b *RealBucket) GetBucketACL(ctx context.Context, bucket string) (bool, error) {
	_, err := b.client.GetBucketAcl(ctx, &s3.GetBucketAclInput{Bucket: aws.String(bucket)})
	return presence("s3 GetBucketAcl", bucket, err)
}

// GetBucketWebsite reports whether a website configuration exists.
func (b *RealBucket) GetBucketWebsite(ctx context.Context, bucket string) (bool, error) {
	_, err := b.client.GetBucketWebsite(ctx, &s3.GetBucketWebsiteInput{Bucket: aws.String(bucket)})
	return presence("s3 GetBucketWebsite", bucket, err)
}

// GetBucketCORS reports whether a CORS configuration exists.
func (b *RealBucket) GetBucketCORS(ctx context.Context, bucket string) (bool, error) {
	_, err := b.client.GetBucketCors(ctx, &s3.GetBucketCorsInput{Bucket: aws.String(bucket)})
	return presence("s3 GetBucketCors", bucket, err)
}

// GetBucketObjectLock reports whether an object lock configuration exists.
func (b *RealBucket) GetBucketObjectLock(ctx context.Context, bucket string) (bool, error) {
	_, err := b.client.GetObjectLockConfiguration(ctx, &s3.GetObjectLockConfigurationInput{Bucket: aws.String(bucket)})
	return presence("s3 GetObjectLockConfiguration", bucket, err)
}

// GetBucketReplication reports whether a replication configuration exists.
func (b *RealBucket) GetBucketReplication(ctx context.Context, bucket string) (bool, error) {
	_, err := b.client.GetBucketReplication(ctx, &s3.GetBucketReplicationInput{Bucket: aws.String(bucket)})
	return presence("s3 GetBucketReplication", bucket, err)
}

// ListAliases returns every alias of the account and region.
func (k *RealKMS) ListAliases(ctx context.Context) ([]Alias, error) {
	input := &kms.ListAliasesInput{}
	var aliases []Alias
	for {
		page, err := k.client.ListAliases(ctx, input)
		if err != nil {
			return nil, opError("kms ListAliases", "", err)
		}
		for _, entry := range page.Aliases {
			aliases = append(aliases, Alias{
				Name:        aws.ToString(entry.AliasName),
				TargetKeyID: aws.ToString(entry.TargetKeyId),
			})
		}
		if page.NextMarker == nil {
			return sortAliases(aliases), nil
		}
		input.Marker = page.NextMarker
	}
}

// sortAliases orders aliases by name, which is the identity a caller reports.
func sortAliases(aliases []Alias) []Alias {
	slices.SortFunc(aliases, func(a, b Alias) int { return strings.Compare(a.Name, b.Name) })
	return aliases
}

// ListRoles returns every role of the account with its ARN and tags.
func (i *RealIAM) ListRoles(ctx context.Context) ([]Role, error) {
	input := &iam.ListRolesInput{}
	var roles []Role
	for {
		page, err := i.client.ListRoles(ctx, input)
		if err != nil {
			return nil, opError("iam ListRoles", "", err)
		}
		for index := range page.Roles {
			roles = append(roles, roleFromSDK(&page.Roles[index]))
		}
		if !page.IsTruncated || page.Marker == nil {
			return roles, nil
		}
		input.Marker = page.Marker
	}
}

// ListPolicies returns every customer managed policy of the account.
func (i *RealIAM) ListPolicies(ctx context.Context) ([]ManagedPolicy, error) {
	input := &iam.ListPoliciesInput{Scope: "Local"}
	var policies []ManagedPolicy
	for {
		page, err := i.client.ListPolicies(ctx, input)
		if err != nil {
			return nil, opError("iam ListPolicies", "", err)
		}
		for _, policy := range page.Policies {
			policies = append(policies, ManagedPolicy{
				ARN:  aws.ToString(policy.Arn),
				Name: aws.ToString(policy.PolicyName),
			})
		}
		if !page.IsTruncated || page.Marker == nil {
			slices.SortFunc(policies, func(a, b ManagedPolicy) int { return strings.Compare(a.ARN, b.ARN) })
			return policies, nil
		}
		input.Marker = page.Marker
	}
}

// ListInstanceProfiles returns the sorted names of every instance profile.
func (i *RealIAM) ListInstanceProfiles(ctx context.Context) ([]string, error) {
	input := &iam.ListInstanceProfilesInput{}
	var names []string
	for {
		page, err := i.client.ListInstanceProfiles(ctx, input)
		if err != nil {
			return nil, opError("iam ListInstanceProfiles", "", err)
		}
		for _, profile := range page.InstanceProfiles {
			names = append(names, aws.ToString(profile.InstanceProfileName))
		}
		if !page.IsTruncated || page.Marker == nil {
			slices.Sort(names)
			return names, nil
		}
		input.Marker = page.Marker
	}
}

// ListTables returns the sorted names of every DynamoDB table.
func (d *RealDynamo) ListTables(ctx context.Context) ([]string, error) {
	input := &dynamodb.ListTablesInput{}
	var names []string
	for {
		page, err := d.client.ListTables(ctx, input)
		if err != nil {
			return nil, opError("dynamodb ListTables", "", err)
		}
		names = append(names, page.TableNames...)
		if page.LastEvaluatedTableName == nil {
			slices.Sort(names)
			return names, nil
		}
		input.ExclusiveStartTableName = page.LastEvaluatedTableName
	}
}

// DescribeParameters returns the sorted names of every SSM parameter.
func (s *RealSSM) DescribeParameters(ctx context.Context) ([]string, error) {
	input := &ssm.DescribeParametersInput{}
	var names []string
	for {
		page, err := s.client.DescribeParameters(ctx, input)
		if err != nil {
			return nil, opError("ssm DescribeParameters", "", err)
		}
		for _, parameter := range page.Parameters {
			names = append(names, aws.ToString(parameter.Name))
		}
		if page.NextToken == nil {
			slices.Sort(names)
			return names, nil
		}
		input.NextToken = page.NextToken
	}
}

// ListSecrets returns the metadata of every secret of the account and region.
func (s *RealSecretsManager) ListSecrets(ctx context.Context) ([]Secret, error) {
	input := &secretsmanager.ListSecretsInput{}
	var secrets []Secret
	for {
		page, err := s.client.ListSecrets(ctx, input)
		if err != nil {
			return nil, opError("secretsmanager ListSecrets", "", err)
		}
		for _, entry := range page.SecretList {
			secrets = append(secrets, secretFromSDK(entry.ARN, entry.Name, entry.Description))
		}
		if page.NextToken == nil {
			slices.SortFunc(secrets, func(a, b Secret) int { return strings.Compare(a.ARN, b.ARN) })
			return secrets, nil
		}
		input.NextToken = page.NextToken
	}
}

// RealDiscovery adapts the read-only discovery services to the DiscoveryAPI
// port. It holds one SDK client per service plus a us-east-1 ACM client,
// because CloudFront certificates only exist in us-east-1.
type RealDiscovery struct {
	route53    *route53.Client
	acmRegions []*acm.Client
	cloudfront *cloudfront.Client
	logs       *cloudwatchlogs.Client
	cloudwatch *cloudwatch.Client
	lambda     *lambda.Client
	apigateway *apigatewayv2.Client
	sqs        *sqs.Client
	sns        *sns.Client
	ecr        *ecr.Client
	wafv2      *wafv2.Client
}

// newRealDiscovery builds one client per discovery service from cfg. When the
// configured region is not us-east-1 it also builds a us-east-1 ACM client, so
// CloudFront certificates are inventoried too.
func newRealDiscovery(cfg aws.Config) *RealDiscovery {
	acmClients := []*acm.Client{acm.NewFromConfig(cfg)}
	if cfg.Region != useast1Region {
		east := cfg.Copy()
		east.Region = useast1Region
		acmClients = append(acmClients, acm.NewFromConfig(east))
	}
	return &RealDiscovery{
		route53:    route53.NewFromConfig(cfg),
		acmRegions: acmClients,
		cloudfront: cloudfront.NewFromConfig(cfg),
		logs:       cloudwatchlogs.NewFromConfig(cfg),
		cloudwatch: cloudwatch.NewFromConfig(cfg),
		lambda:     lambda.NewFromConfig(cfg),
		apigateway: apigatewayv2.NewFromConfig(cfg),
		sqs:        sqs.NewFromConfig(cfg),
		sns:        sns.NewFromConfig(cfg),
		ecr:        ecr.NewFromConfig(cfg),
		wafv2:      wafv2.NewFromConfig(cfg),
	}
}

// ListHostedZones returns every hosted zone of the account.
func (d *RealDiscovery) ListHostedZones(ctx context.Context) ([]HostedZone, error) {
	input := &route53.ListHostedZonesInput{}
	var zones []HostedZone
	for {
		page, err := d.route53.ListHostedZones(ctx, input)
		if err != nil {
			return nil, opError("route53 ListHostedZones", "", err)
		}
		for _, zone := range page.HostedZones {
			zones = append(zones, HostedZone{
				ID:   strings.TrimPrefix(aws.ToString(zone.Id), hostedZonePrefix),
				Name: aws.ToString(zone.Name),
			})
		}
		if !page.IsTruncated || page.NextMarker == nil {
			slices.SortFunc(zones, func(a, b HostedZone) int { return strings.Compare(a.ID, b.ID) })
			return zones, nil
		}
		input.Marker = page.NextMarker
	}
}

// ListResourceRecordSets returns every record set of one hosted zone.
func (d *RealDiscovery) ListResourceRecordSets(ctx context.Context, zoneID string) ([]RecordSet, error) {
	input := &route53.ListResourceRecordSetsInput{HostedZoneId: aws.String(zoneID)}
	var sets []RecordSet
	for {
		page, err := d.route53.ListResourceRecordSets(ctx, input)
		if err != nil {
			return nil, opError("route53 ListResourceRecordSets", zoneID, err)
		}
		for _, set := range page.ResourceRecordSets {
			sets = append(sets, recordSetFromSDK(zoneID, set))
		}
		if !page.IsTruncated || page.NextRecordName == nil {
			return sortRecordSets(sets), nil
		}
		input.StartRecordName = page.NextRecordName
		input.StartRecordType = page.NextRecordType
		input.StartRecordIdentifier = page.NextRecordIdentifier
	}
}

// recordSetFromSDK converts one SDK record set into the port value type.
func recordSetFromSDK(zoneID string, set route53types.ResourceRecordSet) RecordSet {
	return RecordSet{
		ZoneID:        zoneID,
		Name:          aws.ToString(set.Name),
		Type:          string(set.Type),
		SetIdentifier: aws.ToString(set.SetIdentifier),
	}
}

// sortRecordSets orders record sets by name then type then identifier.
func sortRecordSets(sets []RecordSet) []RecordSet {
	slices.SortFunc(sets, func(a, b RecordSet) int {
		if order := strings.Compare(a.Name, b.Name); order != 0 {
			return order
		}
		if order := strings.Compare(a.Type, b.Type); order != 0 {
			return order
		}
		return strings.Compare(a.SetIdentifier, b.SetIdentifier)
	})
	return sets
}

// ListCertificates returns every certificate of the configured region and of
// us-east-1, deduplicated by ARN.
func (d *RealDiscovery) ListCertificates(ctx context.Context) ([]Certificate, error) {
	seen := map[string]bool{}
	var out []Certificate
	for _, client := range d.acmRegions {
		certificates, err := listACMCertificates(ctx, client)
		if err != nil {
			return nil, err
		}
		for _, certificate := range certificates {
			if seen[certificate.ARN] {
				continue
			}
			seen[certificate.ARN] = true
			out = append(out, certificate)
		}
	}
	slices.SortFunc(out, func(a, b Certificate) int { return strings.Compare(a.ARN, b.ARN) })
	return out, nil
}

// listACMCertificates lists the certificates of one region.
func listACMCertificates(ctx context.Context, client *acm.Client) ([]Certificate, error) {
	input := &acm.ListCertificatesInput{}
	var out []Certificate
	for {
		page, err := client.ListCertificates(ctx, input)
		if err != nil {
			return nil, opError("acm ListCertificates", "", err)
		}
		for _, summary := range page.CertificateSummaryList {
			out = append(out, Certificate{
				ARN:        aws.ToString(summary.CertificateArn),
				DomainName: aws.ToString(summary.DomainName),
			})
		}
		if page.NextToken == nil {
			return out, nil
		}
		input.NextToken = page.NextToken
	}
}

// ListDistributions returns every CloudFront distribution.
func (d *RealDiscovery) ListDistributions(ctx context.Context) ([]Distribution, error) {
	input := &cloudfront.ListDistributionsInput{}
	var out []Distribution
	for {
		page, err := d.cloudfront.ListDistributions(ctx, input)
		if err != nil {
			return nil, opError("cloudfront ListDistributions", "", err)
		}
		if page.DistributionList != nil {
			for _, summary := range page.DistributionList.Items {
				out = append(out, Distribution{ID: aws.ToString(summary.Id), Comment: aws.ToString(summary.Comment)})
			}
		}
		next := cloudfrontNextMarker(page.DistributionList != nil &&
			aws.ToBool(page.DistributionList.IsTruncated), markerOf(page.DistributionList))
		if next == nil {
			slices.SortFunc(out, func(a, b Distribution) int { return strings.Compare(a.ID, b.ID) })
			return out, nil
		}
		input.Marker = next
	}
}

// markerOf returns the NextMarker of a distribution list, or nil when the list
// is absent.
func markerOf(list *cloudfronttypes.DistributionList) *string {
	if list == nil {
		return nil
	}
	return list.NextMarker
}

// cloudfrontNextMarker returns the marker of a next page only when the page was
// truncated and carries one.
func cloudfrontNextMarker(truncated bool, next *string) *string {
	if !truncated || next == nil {
		return nil
	}
	return next
}

// ListCloudFrontFunctions returns the sorted names of every CloudFront function.
func (d *RealDiscovery) ListCloudFrontFunctions(ctx context.Context) ([]string, error) {
	input := &cloudfront.ListFunctionsInput{}
	var names []string
	for {
		page, err := d.cloudfront.ListFunctions(ctx, input)
		if err != nil {
			return nil, opError("cloudfront ListFunctions", "", err)
		}
		if page.FunctionList != nil {
			for _, summary := range page.FunctionList.Items {
				names = append(names, aws.ToString(summary.Name))
			}
		}
		if next := functionNextMarker(page.FunctionList); next == nil {
			slices.Sort(names)
			return names, nil
		} else {
			input.Marker = next
		}
	}
}

// functionNextMarker returns the NextMarker of a function list.
func functionNextMarker(list *cloudfronttypes.FunctionList) *string {
	if list == nil {
		return nil
	}
	return list.NextMarker
}

// ListOriginAccessIdentities returns the sorted ids of every origin access
// identity.
func (d *RealDiscovery) ListOriginAccessIdentities(ctx context.Context) ([]string, error) {
	input := &cloudfront.ListCloudFrontOriginAccessIdentitiesInput{}
	var ids []string
	for {
		page, err := d.cloudfront.ListCloudFrontOriginAccessIdentities(ctx, input)
		if err != nil {
			return nil, opError("cloudfront ListCloudFrontOriginAccessIdentities", "", err)
		}
		list := page.CloudFrontOriginAccessIdentityList
		if list != nil {
			for _, summary := range list.Items {
				ids = append(ids, aws.ToString(summary.Id))
			}
		}
		next := cloudfrontNextMarker(list != nil && aws.ToBool(list.IsTruncated), identityNextMarker(list))
		if next == nil {
			slices.Sort(ids)
			return ids, nil
		}
		input.Marker = next
	}
}

// identityNextMarker returns the NextMarker of an origin access identity list.
func identityNextMarker(list *cloudfronttypes.CloudFrontOriginAccessIdentityList) *string {
	if list == nil {
		return nil
	}
	return list.NextMarker
}

// ListOriginAccessControls returns every origin access control.
func (d *RealDiscovery) ListOriginAccessControls(ctx context.Context) ([]NamedID, error) {
	input := &cloudfront.ListOriginAccessControlsInput{}
	var out []NamedID
	for {
		page, err := d.cloudfront.ListOriginAccessControls(ctx, input)
		if err != nil {
			return nil, opError("cloudfront ListOriginAccessControls", "", err)
		}
		list := page.OriginAccessControlList
		if list != nil {
			for _, item := range list.Items {
				out = append(out, NamedID{ID: aws.ToString(item.Id), Name: aws.ToString(item.Name)})
			}
		}
		next := cloudfrontNextMarker(list != nil && aws.ToBool(list.IsTruncated), controlNextMarker(list))
		if next == nil {
			return sortNamedIDs(out), nil
		}
		input.Marker = next
	}
}

// controlNextMarker returns the NextMarker of an origin access control list.
func controlNextMarker(list *cloudfronttypes.OriginAccessControlList) *string {
	if list == nil {
		return nil
	}
	return list.NextMarker
}

// ListCachePolicies returns every CloudFront cache policy.
func (d *RealDiscovery) ListCachePolicies(ctx context.Context) ([]NamedID, error) {
	input := &cloudfront.ListCachePoliciesInput{}
	var out []NamedID
	for {
		page, err := d.cloudfront.ListCachePolicies(ctx, input)
		if err != nil {
			return nil, opError("cloudfront ListCachePolicies", "", err)
		}
		list := page.CachePolicyList
		if list != nil {
			for _, item := range list.Items {
				if item.CachePolicy == nil {
					continue
				}
				out = append(out, NamedID{ID: aws.ToString(item.CachePolicy.Id)})
			}
		}
		if next := policyNextMarker(list); next == nil {
			return sortNamedIDs(out), nil
		} else {
			input.Marker = next
		}
	}
}

// policyNextMarker returns the NextMarker of a cache policy list.
func policyNextMarker(list *cloudfronttypes.CachePolicyList) *string {
	if list == nil {
		return nil
	}
	return list.NextMarker
}

// sortNamedIDs orders named ids by id then name.
func sortNamedIDs(items []NamedID) []NamedID {
	slices.SortFunc(items, func(a, b NamedID) int {
		if order := strings.Compare(a.ID, b.ID); order != 0 {
			return order
		}
		return strings.Compare(a.Name, b.Name)
	})
	return items
}

// DescribeLogGroups returns the sorted names of every log group.
func (d *RealDiscovery) DescribeLogGroups(ctx context.Context) ([]string, error) {
	input := &cloudwatchlogs.DescribeLogGroupsInput{}
	var names []string
	for {
		page, err := d.logs.DescribeLogGroups(ctx, input)
		if err != nil {
			return nil, opError("logs DescribeLogGroups", "", err)
		}
		for _, group := range page.LogGroups {
			names = append(names, aws.ToString(group.LogGroupName))
		}
		if page.NextToken == nil {
			slices.Sort(names)
			return names, nil
		}
		input.NextToken = page.NextToken
	}
}

// DescribeMetricFilters returns the sorted names of the metric filters of one
// log group.
func (d *RealDiscovery) DescribeMetricFilters(ctx context.Context, logGroup string) ([]string, error) {
	input := &cloudwatchlogs.DescribeMetricFiltersInput{LogGroupName: aws.String(logGroup)}
	var names []string
	for {
		page, err := d.logs.DescribeMetricFilters(ctx, input)
		if err != nil {
			return nil, opError("logs DescribeMetricFilters", logGroup, err)
		}
		for _, filter := range page.MetricFilters {
			names = append(names, aws.ToString(filter.FilterName))
		}
		if page.NextToken == nil {
			slices.Sort(names)
			return names, nil
		}
		input.NextToken = page.NextToken
	}
}

// DescribeResourcePolicies returns the sorted names of every log resource
// policy.
func (d *RealDiscovery) DescribeResourcePolicies(ctx context.Context) ([]string, error) {
	input := &cloudwatchlogs.DescribeResourcePoliciesInput{}
	var names []string
	for {
		page, err := d.logs.DescribeResourcePolicies(ctx, input)
		if err != nil {
			return nil, opError("logs DescribeResourcePolicies", "", err)
		}
		for _, policy := range page.ResourcePolicies {
			names = append(names, aws.ToString(policy.PolicyName))
		}
		if page.NextToken == nil {
			slices.Sort(names)
			return names, nil
		}
		input.NextToken = page.NextToken
	}
}

// DescribeAlarms returns the sorted names of every metric alarm.
func (d *RealDiscovery) DescribeAlarms(ctx context.Context) ([]string, error) {
	input := &cloudwatch.DescribeAlarmsInput{}
	var names []string
	for {
		page, err := d.cloudwatch.DescribeAlarms(ctx, input)
		if err != nil {
			return nil, opError("cloudwatch DescribeAlarms", "", err)
		}
		for _, alarm := range page.MetricAlarms {
			names = append(names, aws.ToString(alarm.AlarmName))
		}
		if page.NextToken == nil {
			slices.Sort(names)
			return names, nil
		}
		input.NextToken = page.NextToken
	}
}

// ListLambdaFunctions returns every Lambda function.
func (d *RealDiscovery) ListLambdaFunctions(ctx context.Context) ([]Function, error) {
	input := &lambda.ListFunctionsInput{}
	var out []Function
	for {
		page, err := d.lambda.ListFunctions(ctx, input)
		if err != nil {
			return nil, opError("lambda ListFunctions", "", err)
		}
		for _, function := range page.Functions {
			out = append(out, Function{Name: aws.ToString(function.FunctionName)})
		}
		if page.NextMarker == nil {
			slices.SortFunc(out, func(a, b Function) int { return strings.Compare(a.Name, b.Name) })
			return out, nil
		}
		input.Marker = page.NextMarker
	}
}

// ListFunctionPolicyStatements returns the sorted statement ids of the resource
// policy of one function, or nil when the function has no policy.
func (d *RealDiscovery) ListFunctionPolicyStatements(ctx context.Context, functionName string) ([]string, error) {
	out, err := d.lambda.GetPolicy(ctx, &lambda.GetPolicyInput{FunctionName: aws.String(functionName)})
	if err != nil {
		if errors.Is(translateError(err), ErrNotFound) {
			return nil, nil
		}
		return nil, opError("lambda GetPolicy", functionName, err)
	}
	return policyStatementIDs(aws.ToString(out.Policy)), nil
}

// policyStatementIDs returns the sorted Sid of every statement of a policy
// document. A statement without a Sid carries no import id and is left out.
func policyStatementIDs(document string) []string {
	var parsed struct {
		Statement json.RawMessage `json:"Statement"`
	}
	if err := json.Unmarshal([]byte(document), &parsed); err != nil {
		return nil
	}
	type statement struct {
		Sid string `json:"Sid"`
	}
	var statements []statement
	if err := json.Unmarshal(parsed.Statement, &statements); err != nil {
		var single statement
		if singleErr := json.Unmarshal(parsed.Statement, &single); singleErr != nil {
			return nil
		}
		statements = []statement{single}
	}
	ids := make([]string, 0, len(statements))
	for _, entry := range statements {
		if entry.Sid != "" {
			ids = append(ids, entry.Sid)
		}
	}
	slices.Sort(ids)
	return ids
}

// ListEventSourceMappings returns the sorted UUIDs of every event source
// mapping.
func (d *RealDiscovery) ListEventSourceMappings(ctx context.Context) ([]string, error) {
	input := &lambda.ListEventSourceMappingsInput{}
	var uuids []string
	for {
		page, err := d.lambda.ListEventSourceMappings(ctx, input)
		if err != nil {
			return nil, opError("lambda ListEventSourceMappings", "", err)
		}
		for _, mapping := range page.EventSourceMappings {
			uuids = append(uuids, aws.ToString(mapping.UUID))
		}
		if page.NextMarker == nil {
			slices.Sort(uuids)
			return uuids, nil
		}
		input.Marker = page.NextMarker
	}
}

// ListAPIs returns the id and name of every API Gateway v2 API.
func (d *RealDiscovery) ListAPIs(ctx context.Context) ([]NamedID, error) {
	input := &apigatewayv2.GetApisInput{}
	var out []NamedID
	for {
		page, err := d.apigateway.GetApis(ctx, input)
		if err != nil {
			return nil, opError("apigatewayv2 GetApis", "", err)
		}
		for _, api := range page.Items {
			out = append(out, NamedID{ID: aws.ToString(api.ApiId), Name: aws.ToString(api.Name)})
		}
		if page.NextToken == nil {
			return sortNamedIDs(out), nil
		}
		input.NextToken = page.NextToken
	}
}

// ListStages returns every stage of one API.
func (d *RealDiscovery) ListStages(ctx context.Context, apiID string) ([]Stage, error) {
	input := &apigatewayv2.GetStagesInput{ApiId: aws.String(apiID)}
	var out []Stage
	for {
		page, err := d.apigateway.GetStages(ctx, input)
		if err != nil {
			return nil, opError("apigatewayv2 GetStages", apiID, err)
		}
		for _, stage := range page.Items {
			out = append(out, Stage{APIID: apiID, Name: aws.ToString(stage.StageName)})
		}
		if page.NextToken == nil {
			slices.SortFunc(out, func(a, b Stage) int { return strings.Compare(a.Name, b.Name) })
			return out, nil
		}
		input.NextToken = page.NextToken
	}
}

// ListRoutes returns every route of one API.
func (d *RealDiscovery) ListRoutes(ctx context.Context, apiID string) ([]Route, error) {
	input := &apigatewayv2.GetRoutesInput{ApiId: aws.String(apiID)}
	var out []Route
	for {
		page, err := d.apigateway.GetRoutes(ctx, input)
		if err != nil {
			return nil, opError("apigatewayv2 GetRoutes", apiID, err)
		}
		for _, route := range page.Items {
			out = append(out, Route{
				APIID: apiID,
				ID:    aws.ToString(route.RouteId),
				Key:   aws.ToString(route.RouteKey),
			})
		}
		if page.NextToken == nil {
			slices.SortFunc(out, func(a, b Route) int { return strings.Compare(a.ID, b.ID) })
			return out, nil
		}
		input.NextToken = page.NextToken
	}
}

// ListIntegrations returns the id and name of every integration of one API.
func (d *RealDiscovery) ListIntegrations(ctx context.Context, apiID string) ([]NamedID, error) {
	input := &apigatewayv2.GetIntegrationsInput{ApiId: aws.String(apiID)}
	var out []NamedID
	for {
		page, err := d.apigateway.GetIntegrations(ctx, input)
		if err != nil {
			return nil, opError("apigatewayv2 GetIntegrations", apiID, err)
		}
		for _, integration := range page.Items {
			out = append(out, NamedID{
				ID:   aws.ToString(integration.IntegrationId),
				Name: string(integration.IntegrationType),
			})
		}
		if page.NextToken == nil {
			return sortNamedIDs(out), nil
		}
		input.NextToken = page.NextToken
	}
}

// ListAuthorizers returns the id and name of every authorizer of one API.
func (d *RealDiscovery) ListAuthorizers(ctx context.Context, apiID string) ([]NamedID, error) {
	input := &apigatewayv2.GetAuthorizersInput{ApiId: aws.String(apiID)}
	var out []NamedID
	for {
		page, err := d.apigateway.GetAuthorizers(ctx, input)
		if err != nil {
			return nil, opError("apigatewayv2 GetAuthorizers", apiID, err)
		}
		for _, authorizer := range page.Items {
			out = append(out, NamedID{
				ID:   aws.ToString(authorizer.AuthorizerId),
				Name: aws.ToString(authorizer.Name),
			})
		}
		if page.NextToken == nil {
			return sortNamedIDs(out), nil
		}
		input.NextToken = page.NextToken
	}
}

// ListRouteResponses returns the sorted response ids of one route.
func (d *RealDiscovery) ListRouteResponses(ctx context.Context, apiID, routeID string) ([]string, error) {
	input := &apigatewayv2.GetRouteResponsesInput{
		ApiId:   aws.String(apiID),
		RouteId: aws.String(routeID),
	}
	var ids []string
	for {
		page, err := d.apigateway.GetRouteResponses(ctx, input)
		if err != nil {
			return nil, opError("apigatewayv2 GetRouteResponses", apiID+"/"+routeID, err)
		}
		for _, response := range page.Items {
			ids = append(ids, aws.ToString(response.RouteResponseId))
		}
		if page.NextToken == nil {
			slices.Sort(ids)
			return ids, nil
		}
		input.NextToken = page.NextToken
	}
}

// sqsAttributeNames selects only the policy attribute of a queue, so no other
// queue setting is read.
func sqsAttributeNames() []sqstypes.QueueAttributeName {
	return []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNamePolicy}
}

// ListQueues returns the sorted URLs of every SQS queue.
func (d *RealDiscovery) ListQueues(ctx context.Context) ([]string, error) {
	input := &sqs.ListQueuesInput{}
	var urls []string
	for {
		page, err := d.sqs.ListQueues(ctx, input)
		if err != nil {
			return nil, opError("sqs ListQueues", "", err)
		}
		urls = append(urls, page.QueueUrls...)
		if page.NextToken == nil {
			slices.Sort(urls)
			return urls, nil
		}
		input.NextToken = page.NextToken
	}
}

// GetQueuePolicy returns the policy document of a queue, or ErrNotFound when it
// has none.
func (d *RealDiscovery) GetQueuePolicy(ctx context.Context, queueURL string) (string, error) {
	out, err := d.sqs.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl:       aws.String(queueURL),
		AttributeNames: sqsAttributeNames(),
	})
	if err != nil {
		return "", opError("sqs GetQueueAttributes", queueURL, err)
	}
	policy := out.Attributes["Policy"]
	if policy == "" {
		return "", notFoundError("sqs GetQueueAttributes", queueURL)
	}
	return policy, nil
}

// ListTopics returns the sorted ARNs of every SNS topic.
func (d *RealDiscovery) ListTopics(ctx context.Context) ([]string, error) {
	input := &sns.ListTopicsInput{}
	var arns []string
	for {
		page, err := d.sns.ListTopics(ctx, input)
		if err != nil {
			return nil, opError("sns ListTopics", "", err)
		}
		for _, topic := range page.Topics {
			arns = append(arns, aws.ToString(topic.TopicArn))
		}
		if page.NextToken == nil {
			slices.Sort(arns)
			return arns, nil
		}
		input.NextToken = page.NextToken
	}
}

// GetTopicPolicy returns the policy document of a topic, or ErrNotFound when it
// has none.
func (d *RealDiscovery) GetTopicPolicy(ctx context.Context, topicARN string) (string, error) {
	out, err := d.sns.GetTopicAttributes(ctx, &sns.GetTopicAttributesInput{TopicArn: aws.String(topicARN)})
	if err != nil {
		return "", opError("sns GetTopicAttributes", topicARN, err)
	}
	policy := out.Attributes["Policy"]
	if policy == "" {
		return "", notFoundError("sns GetTopicAttributes", topicARN)
	}
	return policy, nil
}

// ListRepositories returns the sorted names of every ECR repository.
func (d *RealDiscovery) ListRepositories(ctx context.Context) ([]string, error) {
	input := &ecr.DescribeRepositoriesInput{}
	var names []string
	for {
		page, err := d.ecr.DescribeRepositories(ctx, input)
		if err != nil {
			return nil, opError("ecr DescribeRepositories", "", err)
		}
		for _, repository := range page.Repositories {
			names = append(names, aws.ToString(repository.RepositoryName))
		}
		if page.NextToken == nil {
			slices.Sort(names)
			return names, nil
		}
		input.NextToken = page.NextToken
	}
}

// GetRepositoryPolicy returns the policy document of a repository, or
// ErrNotFound when it has none.
func (d *RealDiscovery) GetRepositoryPolicy(ctx context.Context, repository string) (string, error) {
	out, err := d.ecr.GetRepositoryPolicy(ctx, &ecr.GetRepositoryPolicyInput{
		RepositoryName: aws.String(repository),
	})
	if err != nil {
		return "", opError("ecr GetRepositoryPolicy", repository, err)
	}
	policy := aws.ToString(out.PolicyText)
	if policy == "" {
		return "", notFoundError("ecr GetRepositoryPolicy", repository)
	}
	return policy, nil
}

// GetLifecyclePolicy returns the lifecycle policy of a repository, or
// ErrNotFound when it has none.
func (d *RealDiscovery) GetLifecyclePolicy(ctx context.Context, repository string) (string, error) {
	out, err := d.ecr.GetLifecyclePolicy(ctx, &ecr.GetLifecyclePolicyInput{
		RepositoryName: aws.String(repository),
	})
	if err != nil {
		return "", opError("ecr GetLifecyclePolicy", repository, err)
	}
	policy := aws.ToString(out.LifecyclePolicyText)
	if policy == "" {
		return "", notFoundError("ecr GetLifecyclePolicy", repository)
	}
	return policy, nil
}

// ListWebACLs returns every WAFv2 web ACL of one scope.
func (d *RealDiscovery) ListWebACLs(ctx context.Context, scope string) ([]WebACL, error) {
	input := &wafv2.ListWebACLsInput{Scope: wafv2types.Scope(scope)}
	var out []WebACL
	for {
		page, err := d.wafv2.ListWebACLs(ctx, input)
		if err != nil {
			return nil, opError("wafv2 ListWebACLs", scope, err)
		}
		for _, summary := range page.WebACLs {
			out = append(out, WebACL{
				ID:    aws.ToString(summary.Id),
				Name:  aws.ToString(summary.Name),
				ARN:   aws.ToString(summary.ARN),
				Scope: scope,
			})
		}
		if page.NextMarker == nil {
			slices.SortFunc(out, func(a, b WebACL) int { return strings.Compare(a.ID, b.ID) })
			return out, nil
		}
		input.NextMarker = page.NextMarker
	}
}

// ListResourcesForWebACL returns the sorted ARNs a web ACL is associated with.
func (d *RealDiscovery) ListResourcesForWebACL(ctx context.Context, webACLARN string) ([]string, error) {
	out, err := d.wafv2.ListResourcesForWebACL(ctx, &wafv2.ListResourcesForWebACLInput{
		WebACLArn: aws.String(webACLARN),
	})
	if err != nil {
		return nil, opError("wafv2 ListResourcesForWebACL", webACLARN, err)
	}
	arns := slices.Clone(out.ResourceArns)
	slices.Sort(arns)
	return arns, nil
}
