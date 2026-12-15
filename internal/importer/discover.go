package importer

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
)

// Ports are the AWS ports the import audit reads. *awsapi.Clients satisfies it,
// so the audit depends on the ports only and a test injects the in-memory
// fakes. Every method used here is read-only.
type Ports struct {
	Discovery awsapi.DiscoveryAPI
	Bucket    awsapi.BucketAPI
	KMS       awsapi.KMSAPI
	IAM       awsapi.IAMAPI
	Dynamo    awsapi.DynamoAPI
	SSM       awsapi.SSMAPI
	Secrets   awsapi.SecretsManagerAPI
}

// LiveResource is one live AWS resource the audit discovered. Identity is the
// import id AWS reported, Name is the human name used as evidence and Attrs
// carries the discovered values the matcher compares with the HCL literals.
type LiveResource struct {
	Type     string
	Identity string
	Name     string
	Attrs    map[string]string
	Tags     map[string]string
}

// Discover runs the discovery calls of every declared supported type and
// returns the live resources with the errors of the services that failed. A
// failing service never stops the others: the audit reports it as partial.
func Discover(ctx context.Context, ports Ports, declared []string) ([]LiveResource, []ServiceError) {
	d := &discoverer{ports: ports, wanted: map[string]bool{}}
	for _, resourceType := range declared {
		d.wanted[resourceType] = true
	}
	discoveries := []func(context.Context){
		d.discoverS3, d.discoverRoute53, d.discoverACM, d.discoverCloudFront,
		d.discoverKMS, d.discoverLogs, d.discoverCloudWatch, d.discoverIAM,
		d.discoverLambda, d.discoverAPIGateway, d.discoverSQS, d.discoverSNS,
		d.discoverDynamo, d.discoverECR, d.discoverSecretsManager, d.discoverSSM,
		d.discoverWAF,
	}
	for _, discover := range discoveries {
		discover(ctx)
	}
	slices.SortFunc(d.live, func(a, b LiveResource) int {
		if order := strings.Compare(a.Type, b.Type); order != 0 {
			return order
		}
		return strings.Compare(a.Identity, b.Identity)
	})
	return d.live, d.errs
}

// discoverer collects the live resources and the per-service failures of one
// discovery run.
type discoverer struct {
	ports  Ports
	wanted map[string]bool
	live   []LiveResource
	errs   []ServiceError
}

// want reports whether any of the given types was declared in the repository.
func (d *discoverer) want(types ...string) bool {
	for _, resourceType := range types {
		if d.wanted[resourceType] {
			return true
		}
	}
	return false
}

// add records one discovered live resource.
func (d *discoverer) add(resource LiveResource) {
	d.live = append(d.live, resource)
}

// fail records one failed discovery call.
func (d *discoverer) fail(service, action string, err error) {
	d.errs = append(d.errs, ServiceError{Service: service, Action: action, Message: err.Error()})
}

// bucketConfigCheck names one aws_s3_bucket_* type and the read that proves
// its live configuration exists.
type bucketConfigCheck struct {
	typ     string
	action  string
	present func(ctx context.Context, ports Ports, bucket string) (bool, error)
}

// bucketConfigChecks is the owner of the S3 subresource checks: a type is only
// emitted when the live configuration exists.
var bucketConfigChecks = []bucketConfigCheck{
	{"aws_s3_bucket_public_access_block", "GetPublicAccessBlock", bucketHasPublicAccessBlock},
	{"aws_s3_bucket_policy", "GetBucketPolicy", bucketHasPolicy},
	{"aws_s3_bucket_versioning", "GetVersioning", bucketHasVersioning},
	{"aws_s3_bucket_server_side_encryption_configuration", "GetEncryption", bucketHasEncryption},
	{"aws_s3_bucket_lifecycle_configuration", "GetLifecycle", bucketHasLifecycle},
	{"aws_s3_bucket_logging", "GetBucketLogging", bucketHasLogging},
	{"aws_s3_bucket_ownership_controls", "GetOwnershipControls", bucketHasOwnershipControls},
	{"aws_s3_bucket_acl", "GetBucketACL", bucketHasACL},
	{"aws_s3_bucket_website_configuration", "GetBucketWebsite", bucketHasWebsite},
	{"aws_s3_bucket_cors_configuration", "GetBucketCORS", bucketHasCORS},
	{"aws_s3_bucket_object_lock_configuration", "GetBucketObjectLock", bucketHasObjectLock},
	{"aws_s3_bucket_replication_configuration", "GetBucketReplication", bucketHasReplication},
}

// discoverS3 lists the buckets and, for each declared subresource type, emits
// one live resource per bucket that carries the live configuration.
func (d *discoverer) discoverS3(ctx context.Context) {
	if !d.want(ServiceS3Types()...) {
		return
	}
	buckets, err := d.ports.Bucket.ListBuckets(ctx)
	if err != nil {
		d.fail(ServiceS3, "ListBuckets", err)
		return
	}
	for _, bucket := range buckets {
		d.addS3Bucket(ctx, bucket)
	}
}

// addS3Bucket emits the bucket itself and every declared configuration that
// exists live.
func (d *discoverer) addS3Bucket(ctx context.Context, bucket string) {
	tags := d.bucketTags(ctx, bucket)
	attrs := map[string]string{attrBucket: bucket}
	if d.wanted[typeS3Bucket] {
		d.add(LiveResource{Type: typeS3Bucket, Identity: bucket, Name: bucket, Attrs: attrs, Tags: tags})
	}
	for _, check := range bucketConfigChecks {
		if !d.wanted[check.typ] {
			continue
		}
		present, err := check.present(ctx, d.ports, bucket)
		if err != nil {
			d.fail(ServiceS3, check.action, err)
			continue
		}
		if present {
			d.add(LiveResource{Type: check.typ, Identity: bucket, Name: bucket, Attrs: attrs, Tags: tags})
		}
	}
}

// bucketTags reads the tags of a bucket. Tagging is optional, so a refused or
// missing tag read leaves the evidence empty instead of failing the audit.
func (d *discoverer) bucketTags(ctx context.Context, bucket string) map[string]string {
	tags, err := d.ports.Bucket.GetBucketTags(ctx, bucket)
	if err != nil {
		return nil
	}
	return tags
}

// ServiceS3Types returns every S3 resource type the audit can discover.
func ServiceS3Types() []string {
	types := make([]string, 0, 1+len(bucketConfigChecks))
	types = append(types, typeS3Bucket)
	for _, check := range bucketConfigChecks {
		types = append(types, check.typ)
	}
	return types
}

// found maps a nil error to a present configuration and ErrNotFound to an
// absent one.
func found(err error) (bool, error) {
	if err == nil {
		return true, nil
	}
	if errors.Is(err, awsapi.ErrNotFound) {
		return false, nil
	}
	return false, err
}

func bucketHasPublicAccessBlock(ctx context.Context, ports Ports, bucket string) (bool, error) {
	_, err := ports.Bucket.GetPublicAccessBlock(ctx, bucket)
	return found(err)
}

func bucketHasPolicy(ctx context.Context, ports Ports, bucket string) (bool, error) {
	_, err := ports.Bucket.GetBucketPolicy(ctx, bucket)
	return found(err)
}

func bucketHasVersioning(ctx context.Context, ports Ports, bucket string) (bool, error) {
	status, err := ports.Bucket.GetVersioning(ctx, bucket)
	if err != nil {
		return found(err)
	}
	return status != awsapi.VersioningUnset, nil
}

func bucketHasEncryption(ctx context.Context, ports Ports, bucket string) (bool, error) {
	_, err := ports.Bucket.GetEncryption(ctx, bucket)
	return found(err)
}

func bucketHasLifecycle(ctx context.Context, ports Ports, bucket string) (bool, error) {
	_, err := ports.Bucket.GetLifecycle(ctx, bucket)
	return found(err)
}

func bucketHasOwnershipControls(ctx context.Context, ports Ports, bucket string) (bool, error) {
	_, err := ports.Bucket.GetOwnershipControls(ctx, bucket)
	return found(err)
}

func bucketHasLogging(ctx context.Context, ports Ports, bucket string) (bool, error) {
	return ports.Bucket.GetBucketLogging(ctx, bucket)
}

func bucketHasACL(ctx context.Context, ports Ports, bucket string) (bool, error) {
	return ports.Bucket.GetBucketACL(ctx, bucket)
}

func bucketHasWebsite(ctx context.Context, ports Ports, bucket string) (bool, error) {
	return ports.Bucket.GetBucketWebsite(ctx, bucket)
}

func bucketHasCORS(ctx context.Context, ports Ports, bucket string) (bool, error) {
	return ports.Bucket.GetBucketCORS(ctx, bucket)
}

func bucketHasObjectLock(ctx context.Context, ports Ports, bucket string) (bool, error) {
	return ports.Bucket.GetBucketObjectLock(ctx, bucket)
}

func bucketHasReplication(ctx context.Context, ports Ports, bucket string) (bool, error) {
	return ports.Bucket.GetBucketReplication(ctx, bucket)
}

// discoverRoute53 lists the hosted zones and, when declared, the record sets
// of every zone.
func (d *discoverer) discoverRoute53(ctx context.Context) {
	if !d.want("aws_route53_zone", "aws_route53_record") {
		return
	}
	zones, err := d.ports.Discovery.ListHostedZones(ctx)
	if err != nil {
		d.fail(ServiceRoute53, "ListHostedZones", err)
		return
	}
	for _, zone := range zones {
		attrs := map[string]string{attrName: strings.TrimSuffix(zone.Name, ".")}
		if d.wanted["aws_route53_zone"] {
			d.add(LiveResource{Type: "aws_route53_zone", Identity: zone.ID, Name: zone.Name, Attrs: attrs})
		}
		if !d.wanted["aws_route53_record"] {
			continue
		}
		d.addZoneRecords(ctx, zone.ID)
	}
}

// addZoneRecords emits one live resource per record set of a zone.
func (d *discoverer) addZoneRecords(ctx context.Context, zoneID string) {
	sets, err := d.ports.Discovery.ListResourceRecordSets(ctx, zoneID)
	if err != nil {
		d.fail(ServiceRoute53, "ListResourceRecordSets", err)
		return
	}
	for _, set := range sets {
		name := strings.TrimSuffix(set.Name, ".")
		attrs := map[string]string{"zone_id": set.ZoneID, attrName: name, "type": set.Type, "set_identifier": set.SetIdentifier}
		d.add(LiveResource{
			Type:     "aws_route53_record",
			Identity: recordIdentity(set.ZoneID, name, set.Type, set.SetIdentifier),
			Name:     name,
			Attrs:    attrs,
		})
	}
}

// recordIdentity renders the import id of a record set.
func recordIdentity(zoneID, name, recordType, setIdentifier string) string {
	parts := []string{zoneID, name, recordType}
	if setIdentifier != "" {
		parts = append(parts, setIdentifier)
	}
	return strings.Join(parts, "_")
}

// discoverACM lists the certificates of both ACM regions.
func (d *discoverer) discoverACM(ctx context.Context) {
	if !d.want("aws_acm_certificate") {
		return
	}
	certificates, err := d.ports.Discovery.ListCertificates(ctx)
	if err != nil {
		d.fail(ServiceACM, "ListCertificates", err)
		return
	}
	for _, certificate := range certificates {
		d.add(LiveResource{
			Type:     "aws_acm_certificate",
			Identity: certificate.ARN,
			Name:     certificate.DomainName,
			Attrs:    map[string]string{"domain_name": certificate.DomainName},
		})
	}
}

// discoverCloudFront lists the CloudFront resources the repository declares.
func (d *discoverer) discoverCloudFront(ctx context.Context) {
	if d.want("aws_cloudfront_distribution") {
		distributions, err := d.ports.Discovery.ListDistributions(ctx)
		if err != nil {
			d.fail(ServiceCloudFront, "ListDistributions", err)
		}
		for _, distribution := range distributions {
			d.add(LiveResource{
				Type:     "aws_cloudfront_distribution",
				Identity: distribution.ID,
				Name:     distribution.Comment,
				Attrs:    map[string]string{attrComment: distribution.Comment},
			})
		}
	}
	if d.want("aws_cloudfront_function") {
		names, err := d.ports.Discovery.ListCloudFrontFunctions(ctx)
		if err != nil {
			d.fail(ServiceCloudFront, "ListCloudFrontFunctions", err)
		}
		for _, name := range names {
			d.add(LiveResource{Type: "aws_cloudfront_function", Identity: name, Name: name, Attrs: map[string]string{attrName: name}})
		}
	}
	if d.want("aws_cloudfront_origin_access_identity") {
		ids, err := d.ports.Discovery.ListOriginAccessIdentities(ctx)
		if err != nil {
			d.fail(ServiceCloudFront, "ListOriginAccessIdentities", err)
		}
		for _, id := range ids {
			d.add(LiveResource{Type: "aws_cloudfront_origin_access_identity", Identity: id})
		}
	}
	d.discoverCloudFrontNamed(ctx, "aws_cloudfront_origin_access_control", "ListOriginAccessControls", d.ports.Discovery.ListOriginAccessControls)
	d.discoverCloudFrontNamed(ctx, "aws_cloudfront_cache_policy", "ListCachePolicies", d.ports.Discovery.ListCachePolicies)
}

// discoverCloudFrontNamed emits the named ids of one CloudFront list call.
func (d *discoverer) discoverCloudFrontNamed(ctx context.Context, resourceType, action string, list func(context.Context) ([]awsapi.NamedID, error)) {
	if !d.wanted[resourceType] {
		return
	}
	items, err := list(ctx)
	if err != nil {
		d.fail(ServiceCloudFront, action, err)
		return
	}
	for _, item := range items {
		d.add(LiveResource{Type: resourceType, Identity: item.ID, Name: item.Name, Attrs: map[string]string{attrName: item.Name}})
	}
}

// discoverKMS lists the keys, the aliases and, when declared, the key policy of
// every key.
func (d *discoverer) discoverKMS(ctx context.Context) {
	if !d.want("aws_kms_key", "aws_kms_alias", "aws_kms_key_policy") {
		return
	}
	if d.want("aws_kms_alias") {
		aliases, err := d.ports.KMS.ListAliases(ctx)
		if err != nil {
			d.fail(ServiceKMS, "ListAliases", err)
		}
		for _, alias := range aliases {
			d.add(LiveResource{Type: "aws_kms_alias", Identity: alias.Name, Name: alias.Name, Attrs: map[string]string{attrName: alias.Name}})
		}
	}
	if !d.want("aws_kms_key", "aws_kms_key_policy") {
		return
	}
	keyIDs, err := d.ports.KMS.ListKeys(ctx)
	if err != nil {
		d.fail(ServiceKMS, "ListKeys", err)
		return
	}
	for _, keyID := range keyIDs {
		d.addKMSKey(ctx, keyID)
	}
}

// addKMSKey emits one key and its key policy when they exist live.
func (d *discoverer) addKMSKey(ctx context.Context, keyID string) {
	if d.wanted["aws_kms_key"] {
		meta, err := d.ports.KMS.DescribeKey(ctx, keyID)
		if err != nil {
			d.fail(ServiceKMS, "DescribeKey", err)
		} else {
			d.add(LiveResource{
				Type:     "aws_kms_key",
				Identity: meta.KeyID,
				Name:     meta.Description,
				Attrs:    map[string]string{"description": meta.Description},
			})
		}
	}
	if !d.wanted["aws_kms_key_policy"] {
		return
	}
	_, err := d.ports.KMS.GetKeyPolicy(ctx, keyID, "default")
	if present, presentErr := found(err); presentErr != nil {
		d.fail(ServiceKMS, "GetKeyPolicy", presentErr)
	} else if present {
		d.add(LiveResource{Type: "aws_kms_key_policy", Identity: keyID, Attrs: map[string]string{"key_id": keyID}})
	}
}

// discoverLogs lists the log groups, their metric filters and the resource
// policies of the account.
func (d *discoverer) discoverLogs(ctx context.Context) {
	if !d.want("aws_cloudwatch_log_group", "aws_cloudwatch_log_metric_filter", "aws_cloudwatch_log_resource_policy") {
		return
	}
	if d.want("aws_cloudwatch_log_resource_policy") {
		names, err := d.ports.Discovery.DescribeResourcePolicies(ctx)
		if err != nil {
			d.fail(ServiceLogs, "DescribeResourcePolicies", err)
		}
		for _, name := range names {
			d.add(LiveResource{Type: "aws_cloudwatch_log_resource_policy", Identity: name, Name: name, Attrs: map[string]string{"policy_name": name}})
		}
	}
	if !d.want("aws_cloudwatch_log_group", "aws_cloudwatch_log_metric_filter") {
		return
	}
	groups, err := d.ports.Discovery.DescribeLogGroups(ctx)
	if err != nil {
		d.fail(ServiceLogs, "DescribeLogGroups", err)
		return
	}
	for _, group := range groups {
		if d.wanted["aws_cloudwatch_log_group"] {
			d.add(LiveResource{Type: "aws_cloudwatch_log_group", Identity: group, Name: group, Attrs: map[string]string{attrName: group}})
		}
		if d.wanted["aws_cloudwatch_log_metric_filter"] {
			d.addMetricFilters(ctx, group)
		}
	}
}

// addMetricFilters emits one live resource per metric filter of a log group.
func (d *discoverer) addMetricFilters(ctx context.Context, group string) {
	names, err := d.ports.Discovery.DescribeMetricFilters(ctx, group)
	if err != nil {
		d.fail(ServiceLogs, "DescribeMetricFilters", err)
		return
	}
	for _, name := range names {
		d.add(LiveResource{
			Type:     "aws_cloudwatch_log_metric_filter",
			Identity: group + ":" + name,
			Name:     name,
			Attrs:    map[string]string{"log_group_name": group, attrName: name},
		})
	}
}

// discoverCloudWatch lists the metric alarms.
func (d *discoverer) discoverCloudWatch(ctx context.Context) {
	if !d.want("aws_cloudwatch_metric_alarm") {
		return
	}
	names, err := d.ports.Discovery.DescribeAlarms(ctx)
	if err != nil {
		d.fail(ServiceCloudWatch, "DescribeAlarms", err)
		return
	}
	for _, name := range names {
		d.add(LiveResource{Type: "aws_cloudwatch_metric_alarm", Identity: name, Name: name, Attrs: map[string]string{"alarm_name": name}})
	}
}

// discoverIAM lists the roles with their inline and attached policies, the
// managed policies, the instance profiles and the OIDC providers.
func (d *discoverer) discoverIAM(ctx context.Context) {
	if d.want("aws_iam_policy") {
		d.discoverIAMManagedPolicies(ctx)
	}
	if d.want("aws_iam_instance_profile") {
		names, err := d.ports.IAM.ListInstanceProfiles(ctx)
		if err != nil {
			d.fail(ServiceIAM, "ListInstanceProfiles", err)
		}
		for _, name := range names {
			d.add(LiveResource{Type: "aws_iam_instance_profile", Identity: name, Name: name, Attrs: map[string]string{attrName: name}})
		}
	}
	if d.want("aws_iam_openid_connect_provider") {
		d.discoverIAMProviders(ctx)
	}
	if d.want("aws_iam_role", "aws_iam_role_policy", "aws_iam_role_policy_attachment") {
		d.discoverIAMRoles(ctx)
	}
}

// discoverIAMManagedPolicies emits the customer managed policies.
func (d *discoverer) discoverIAMManagedPolicies(ctx context.Context) {
	policies, err := d.ports.IAM.ListPolicies(ctx)
	if err != nil {
		d.fail(ServiceIAM, "ListPolicies", err)
		return
	}
	for _, policy := range policies {
		d.add(LiveResource{Type: "aws_iam_policy", Identity: policy.ARN, Name: policy.Name, Attrs: map[string]string{attrName: policy.Name}})
	}
}

// discoverIAMProviders emits the OIDC providers with their URLs.
func (d *discoverer) discoverIAMProviders(ctx context.Context) {
	arns, err := d.ports.IAM.ListOpenIDConnectProviders(ctx)
	if err != nil {
		d.fail(ServiceIAM, "ListOpenIDConnectProviders", err)
		return
	}
	for _, arn := range arns {
		provider, providerErr := d.ports.IAM.GetOpenIDConnectProvider(ctx, arn)
		if providerErr != nil {
			d.fail(ServiceIAM, "GetOpenIDConnectProvider", providerErr)
			continue
		}
		d.add(LiveResource{
			Type:     "aws_iam_openid_connect_provider",
			Identity: provider.ARN,
			Name:     provider.URL,
			Attrs:    map[string]string{"url": provider.URL},
		})
	}
}

// discoverIAMRoles emits the roles and, when declared, their inline and
// attached policies.
func (d *discoverer) discoverIAMRoles(ctx context.Context) {
	roles, err := d.ports.IAM.ListRoles(ctx)
	if err != nil {
		d.fail(ServiceIAM, "ListRoles", err)
		return
	}
	for _, role := range roles {
		if d.wanted["aws_iam_role"] {
			d.add(LiveResource{Type: "aws_iam_role", Identity: role.Name, Name: role.Name, Attrs: map[string]string{attrName: role.Name}, Tags: role.Tags})
		}
		if d.wanted["aws_iam_role_policy"] {
			d.addRolePolicies(ctx, role.Name)
		}
		if d.wanted["aws_iam_role_policy_attachment"] {
			d.addRoleAttachments(ctx, role.Name)
		}
	}
}

// addRolePolicies emits one live resource per inline policy of a role.
func (d *discoverer) addRolePolicies(ctx context.Context, roleName string) {
	names, err := d.ports.IAM.ListRolePolicies(ctx, roleName)
	if err != nil {
		d.fail(ServiceIAM, "ListRolePolicies", err)
		return
	}
	for _, name := range names {
		d.add(LiveResource{
			Type:     "aws_iam_role_policy",
			Identity: roleName + ":" + name,
			Name:     name,
			Attrs:    map[string]string{attrRole: roleName, attrName: name},
		})
	}
}

// addRoleAttachments emits one live resource per managed policy attached to a
// role.
func (d *discoverer) addRoleAttachments(ctx context.Context, roleName string) {
	arns, err := d.ports.IAM.ListAttachedRolePolicies(ctx, roleName)
	if err != nil {
		d.fail(ServiceIAM, "ListAttachedRolePolicies", err)
		return
	}
	for _, arn := range arns {
		d.add(LiveResource{
			Type:     "aws_iam_role_policy_attachment",
			Identity: roleName + "/" + arn,
			Name:     arn,
			Attrs:    map[string]string{attrRole: roleName, "policy_arn": arn},
		})
	}
}

// discoverLambda lists the functions, their resource policies and the event
// source mappings.
func (d *discoverer) discoverLambda(ctx context.Context) {
	if d.want("aws_lambda_event_source_mapping") {
		uuids, err := d.ports.Discovery.ListEventSourceMappings(ctx)
		if err != nil {
			d.fail(ServiceLambda, "ListEventSourceMappings", err)
		}
		for _, uuid := range uuids {
			d.add(LiveResource{Type: "aws_lambda_event_source_mapping", Identity: uuid})
		}
	}
	if !d.want("aws_lambda_function", "aws_lambda_permission") {
		return
	}
	functions, err := d.ports.Discovery.ListLambdaFunctions(ctx)
	if err != nil {
		d.fail(ServiceLambda, "ListLambdaFunctions", err)
		return
	}
	for _, function := range functions {
		if d.wanted["aws_lambda_function"] {
			d.add(LiveResource{Type: "aws_lambda_function", Identity: function.Name, Name: function.Name, Attrs: map[string]string{attrFunctionName: function.Name}})
		}
		if d.wanted["aws_lambda_permission"] {
			d.addLambdaPermissions(ctx, function.Name)
		}
	}
}

// addLambdaPermissions emits one live resource per statement of the resource
// policy of a function.
func (d *discoverer) addLambdaPermissions(ctx context.Context, functionName string) {
	statements, err := d.ports.Discovery.ListFunctionPolicyStatements(ctx, functionName)
	if err != nil {
		d.fail(ServiceLambda, "ListFunctionPolicyStatements", err)
		return
	}
	for _, statement := range statements {
		d.add(LiveResource{
			Type:     "aws_lambda_permission",
			Identity: functionName + "/" + statement,
			Name:     statement,
			Attrs:    map[string]string{attrFunctionName: functionName, "statement_id": statement},
		})
	}
}

// discoverAPIGateway lists the API Gateway v2 APIs and the child resources the
// repository declares.
func (d *discoverer) discoverAPIGateway(ctx context.Context) {
	types := []string{
		typeAPIGatewayAPI, typeAPIGatewayStage, typeAPIGatewayRoute,
		typeAPIGatewayIntegration, typeAPIGatewayAuthorizer, typeAPIGatewayRouteResponse,
	}
	if !d.want(types...) {
		return
	}
	apis, err := d.ports.Discovery.ListAPIs(ctx)
	if err != nil {
		d.fail(ServiceAPIGateway, "ListAPIs", err)
		return
	}
	for _, api := range apis {
		if d.wanted[typeAPIGatewayAPI] {
			d.add(LiveResource{Type: typeAPIGatewayAPI, Identity: api.ID, Name: api.Name, Attrs: map[string]string{attrName: api.Name}})
		}
		d.addAPIChildren(ctx, api.ID)
	}
}

// addAPIChildren emits the declared child resources of one API.
func (d *discoverer) addAPIChildren(ctx context.Context, apiID string) {
	if d.wanted[typeAPIGatewayStage] {
		d.addAPIStages(ctx, apiID)
	}
	if d.wanted[typeAPIGatewayIntegration] {
		d.addAPIIntegrations(ctx, apiID)
	}
	if d.wanted[typeAPIGatewayAuthorizer] {
		d.addAPIAuthorizers(ctx, apiID)
	}
	if d.want(typeAPIGatewayRoute, typeAPIGatewayRouteResponse) {
		d.addAPIRoutes(ctx, apiID)
	}
}

// addAPIStages emits the stages of one API.
func (d *discoverer) addAPIStages(ctx context.Context, apiID string) {
	stages, err := d.ports.Discovery.ListStages(ctx, apiID)
	if err != nil {
		d.fail(ServiceAPIGateway, "ListStages", err)
		return
	}
	for _, stage := range stages {
		d.add(LiveResource{
			Type:     typeAPIGatewayStage,
			Identity: stage.APIID + "/" + stage.Name,
			Name:     stage.Name,
			Attrs:    map[string]string{attrAPIID: stage.APIID, attrName: stage.Name},
		})
	}
}

// addAPIIntegrations emits the integrations of one API.
func (d *discoverer) addAPIIntegrations(ctx context.Context, apiID string) {
	items, err := d.ports.Discovery.ListIntegrations(ctx, apiID)
	if err != nil {
		d.fail(ServiceAPIGateway, "ListIntegrations", err)
		return
	}
	for _, item := range items {
		d.add(LiveResource{
			Type:     typeAPIGatewayIntegration,
			Identity: apiID + "/" + item.ID,
			Name:     item.Name,
			Attrs:    map[string]string{attrAPIID: apiID},
		})
	}
}

// addAPIAuthorizers emits the authorizers of one API.
func (d *discoverer) addAPIAuthorizers(ctx context.Context, apiID string) {
	items, err := d.ports.Discovery.ListAuthorizers(ctx, apiID)
	if err != nil {
		d.fail(ServiceAPIGateway, "ListAuthorizers", err)
		return
	}
	for _, item := range items {
		d.add(LiveResource{
			Type:     typeAPIGatewayAuthorizer,
			Identity: apiID + "/" + item.ID,
			Name:     item.Name,
			Attrs:    map[string]string{attrAPIID: apiID, attrName: item.Name},
		})
	}
}

// addAPIRoutes emits the routes of one API and, when declared, their responses.
func (d *discoverer) addAPIRoutes(ctx context.Context, apiID string) {
	routes, err := d.ports.Discovery.ListRoutes(ctx, apiID)
	if err != nil {
		d.fail(ServiceAPIGateway, "ListRoutes", err)
		return
	}
	for _, route := range routes {
		if d.wanted[typeAPIGatewayRoute] {
			d.add(LiveResource{
				Type:     typeAPIGatewayRoute,
				Identity: apiID + "/" + route.ID,
				Name:     route.Key,
				Attrs:    map[string]string{attrAPIID: apiID, "route_key": route.Key},
			})
		}
		if d.wanted[typeAPIGatewayRouteResponse] {
			d.addRouteResponses(ctx, apiID, route.ID)
		}
	}
}

// addRouteResponses emits the responses of one route.
func (d *discoverer) addRouteResponses(ctx context.Context, apiID, routeID string) {
	ids, err := d.ports.Discovery.ListRouteResponses(ctx, apiID, routeID)
	if err != nil {
		d.fail(ServiceAPIGateway, "ListRouteResponses", err)
		return
	}
	for _, id := range ids {
		d.add(LiveResource{
			Type:     typeAPIGatewayRouteResponse,
			Identity: apiID + "/" + routeID + "/" + id,
			Attrs:    map[string]string{attrAPIID: apiID, "route_id": routeID},
		})
	}
}

// discoverSQS lists the queues and, when declared, their policies.
func (d *discoverer) discoverSQS(ctx context.Context) {
	if !d.want("aws_sqs_queue", "aws_sqs_queue_policy") {
		return
	}
	urls, err := d.ports.Discovery.ListQueues(ctx)
	if err != nil {
		d.fail(ServiceSQS, "ListQueues", err)
		return
	}
	for _, url := range urls {
		name := lastPathSegment(url)
		if d.wanted["aws_sqs_queue"] {
			d.add(LiveResource{Type: "aws_sqs_queue", Identity: url, Name: name, Attrs: map[string]string{attrName: name}})
		}
		if d.wanted["aws_sqs_queue_policy"] {
			d.addQueuePolicy(ctx, url)
		}
	}
}

// addQueuePolicy emits the live policy of a queue when it has one.
func (d *discoverer) addQueuePolicy(ctx context.Context, url string) {
	_, err := d.ports.Discovery.GetQueuePolicy(ctx, url)
	if present, presentErr := found(err); presentErr != nil {
		d.fail(ServiceSQS, "GetQueuePolicy", presentErr)
	} else if present {
		d.add(LiveResource{Type: "aws_sqs_queue_policy", Identity: url, Name: lastPathSegment(url), Attrs: map[string]string{"queue_url": url}})
	}
}

// discoverSNS lists the topics and, when declared, their policies.
func (d *discoverer) discoverSNS(ctx context.Context) {
	if !d.want("aws_sns_topic", "aws_sns_topic_policy") {
		return
	}
	arns, err := d.ports.Discovery.ListTopics(ctx)
	if err != nil {
		d.fail(ServiceSNS, "ListTopics", err)
		return
	}
	for _, arn := range arns {
		name := lastPathSegment(arn)
		if d.wanted["aws_sns_topic"] {
			d.add(LiveResource{Type: "aws_sns_topic", Identity: arn, Name: name, Attrs: map[string]string{attrName: name}})
		}
		if d.wanted["aws_sns_topic_policy"] {
			d.addTopicPolicy(ctx, arn)
		}
	}
}

// addTopicPolicy emits the live policy of a topic when it has one.
func (d *discoverer) addTopicPolicy(ctx context.Context, arn string) {
	_, err := d.ports.Discovery.GetTopicPolicy(ctx, arn)
	if present, presentErr := found(err); presentErr != nil {
		d.fail(ServiceSNS, "GetTopicPolicy", presentErr)
	} else if present {
		d.add(LiveResource{Type: "aws_sns_topic_policy", Identity: arn, Name: lastPathSegment(arn), Attrs: map[string]string{"arn": arn}})
	}
}

// discoverDynamo lists the tables and describes each one, so the adapter also
// proves the table is really there.
func (d *discoverer) discoverDynamo(ctx context.Context) {
	if !d.want("aws_dynamodb_table") {
		return
	}
	names, err := d.ports.Dynamo.ListTables(ctx)
	if err != nil {
		d.fail(ServiceDynamoDB, "ListTables", err)
		return
	}
	for _, name := range names {
		if _, describeErr := d.ports.Dynamo.DescribeTable(ctx, name); describeErr != nil {
			d.fail(ServiceDynamoDB, "DescribeTable", describeErr)
			continue
		}
		d.add(LiveResource{Type: "aws_dynamodb_table", Identity: name, Name: name, Attrs: map[string]string{attrName: name}})
	}
}

// discoverECR lists the repositories and, when declared, their lifecycle and
// repository policies.
func (d *discoverer) discoverECR(ctx context.Context) {
	if !d.want("aws_ecr_repository", "aws_ecr_lifecycle_policy", "aws_ecr_repository_policy") {
		return
	}
	names, err := d.ports.Discovery.ListRepositories(ctx)
	if err != nil {
		d.fail(ServiceECR, "ListRepositories", err)
		return
	}
	for _, name := range names {
		if d.wanted["aws_ecr_repository"] {
			d.add(LiveResource{Type: "aws_ecr_repository", Identity: name, Name: name, Attrs: map[string]string{attrName: name}})
		}
		if d.wanted["aws_ecr_lifecycle_policy"] {
			d.addECRPolicy(ctx, "aws_ecr_lifecycle_policy", "GetLifecyclePolicy", name, d.ports.Discovery.GetLifecyclePolicy)
		}
		if d.wanted["aws_ecr_repository_policy"] {
			d.addECRPolicy(ctx, "aws_ecr_repository_policy", "GetRepositoryPolicy", name, d.ports.Discovery.GetRepositoryPolicy)
		}
	}
}

// addECRPolicy emits one ECR policy when the repository carries it.
func (d *discoverer) addECRPolicy(ctx context.Context, resourceType, action, repository string, read func(context.Context, string) (string, error)) {
	_, err := read(ctx, repository)
	if present, presentErr := found(err); presentErr != nil {
		d.fail(ServiceECR, action, presentErr)
	} else if present {
		d.add(LiveResource{
			Type:     resourceType,
			Identity: repository,
			Name:     repository,
			Attrs:    map[string]string{attrRepository: repository},
		})
	}
}

// discoverSecretsManager lists the secrets and, when declared, their versions.
// Only the metadata of a version is used; a value is never read into the
// report.
func (d *discoverer) discoverSecretsManager(ctx context.Context) {
	if !d.want("aws_secretsmanager_secret", "aws_secretsmanager_secret_version") {
		return
	}
	secrets, err := d.ports.Secrets.ListSecrets(ctx)
	if err != nil {
		d.fail(ServiceSecretsManager, "ListSecrets", err)
		return
	}
	for _, secret := range secrets {
		name := lastPathSegment(secret.Name)
		if d.wanted["aws_secretsmanager_secret"] {
			d.add(LiveResource{Type: "aws_secretsmanager_secret", Identity: secret.ARN, Name: name, Attrs: map[string]string{attrName: name}})
		}
		if d.wanted["aws_secretsmanager_secret_version"] {
			d.addSecretVersion(ctx, secret.ARN)
		}
	}
}

// addSecretVersion emits the metadata of one secret version. The value stays
// inside the port call and is discarded.
func (d *discoverer) addSecretVersion(ctx context.Context, secretARN string) {
	if _, err := d.ports.Secrets.DescribeSecret(ctx, secretARN); err != nil {
		if present, presentErr := found(err); presentErr != nil {
			d.fail(ServiceSecretsManager, "DescribeSecret", presentErr)
		} else if !present {
			return
		}
	}
	if _, valueErr := d.ports.Secrets.GetSecretValue(ctx, secretARN); valueErr != nil {
		if present, presentErr := found(valueErr); presentErr != nil {
			d.fail(ServiceSecretsManager, "GetSecretValue", presentErr)
		} else if !present {
			return
		}
	}
	d.add(LiveResource{
		Type:     "aws_secretsmanager_secret_version",
		Identity: secretARN,
		Name:     secretARN,
		Attrs:    map[string]string{"secret_id": secretARN},
	})
}

// discoverSSM lists the parameters by name. The value is read only to prove
// the parameter is readable and is never kept.
func (d *discoverer) discoverSSM(ctx context.Context) {
	if !d.want("aws_ssm_parameter") {
		return
	}
	names, err := d.ports.SSM.DescribeParameters(ctx)
	if err != nil {
		d.fail(ServiceSSM, "DescribeParameters", err)
		return
	}
	for _, name := range names {
		if _, paramErr := d.ports.SSM.GetParameter(ctx, name); paramErr != nil {
			if present, presentErr := found(paramErr); presentErr != nil {
				d.fail(ServiceSSM, "GetParameter", presentErr)
			} else if !present {
				continue
			}
		}
		d.add(LiveResource{Type: "aws_ssm_parameter", Identity: name, Name: name, Attrs: map[string]string{attrName: name}})
	}
}

// discoverWAF lists the regional and CloudFront web ACLs and, when declared,
// the resources each one is associated with.
func (d *discoverer) discoverWAF(ctx context.Context) {
	if !d.want("aws_wafv2_web_acl", "aws_wafv2_web_acl_association") {
		return
	}
	for _, scope := range []string{"REGIONAL", "CLOUDFRONT"} {
		acls, err := d.ports.Discovery.ListWebACLs(ctx, scope)
		if err != nil {
			d.fail(ServiceWAFv2, "ListWebACLs", err)
			continue
		}
		for _, acl := range acls {
			d.addWAFACL(ctx, acl)
		}
	}
}

// addWAFACL emits one web ACL and its associations.
func (d *discoverer) addWAFACL(ctx context.Context, acl awsapi.WebACL) {
	if d.wanted["aws_wafv2_web_acl"] {
		d.add(LiveResource{
			Type:     "aws_wafv2_web_acl",
			Identity: acl.ID + "/" + acl.Name + "/" + acl.Scope,
			Name:     acl.Name,
			Attrs:    map[string]string{attrName: acl.Name, "scope": acl.Scope},
		})
	}
	if !d.wanted["aws_wafv2_web_acl_association"] {
		return
	}
	resources, err := d.ports.Discovery.ListResourcesForWebACL(ctx, acl.ARN)
	if err != nil {
		d.fail(ServiceWAFv2, "ListResourcesForWebACL", err)
		return
	}
	for _, resourceARN := range resources {
		d.add(LiveResource{
			Type:     "aws_wafv2_web_acl_association",
			Identity: acl.ARN + "/" + resourceARN,
			Name:     resourceARN,
			Attrs:    map[string]string{"web_acl_arn": acl.ARN, "resource_arn": resourceARN},
		})
	}
}

// lastPathSegment returns the part after the last slash of a URL or ARN, which
// is the natural name of a queue, a topic or a secret.
func lastPathSegment(value string) string {
	if index := strings.LastIndex(value, "/"); index >= 0 {
		return value[index+1:]
	}
	if index := strings.LastIndex(value, ":"); index >= 0 {
		return value[index+1:]
	}
	return value
}
