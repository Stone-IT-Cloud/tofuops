package importer_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/hclrepo"
	"github.com/Stone-IT-Cloud/tofuops/internal/importer"
)

// Fake account, region and holder used by every importer test.
const (
	testAccount = "454334563305"
	testRegion  = "us-east-1"
)

// testPorts holds one in-memory fake per AWS port the audit reads.
type testPorts struct {
	bucket    *fakes.FakeBucket
	kms       *fakes.FakeKMS
	iam       *fakes.FakeIAM
	dynamo    *fakes.FakeDynamo
	ssm       *fakes.FakeSSM
	secrets   *fakes.FakeSecretsManager
	discovery *fakes.FakeDiscovery
}

// newTestPorts builds a fresh set of seeded-empty fakes.
func newTestPorts() *testPorts {
	return &testPorts{
		bucket:    &fakes.FakeBucket{},
		kms:       &fakes.FakeKMS{Account: testAccount, Region: testRegion},
		iam:       &fakes.FakeIAM{Account: testAccount},
		dynamo:    &fakes.FakeDynamo{Account: testAccount, Region: testRegion},
		ssm:       &fakes.FakeSSM{},
		secrets:   &fakes.FakeSecretsManager{Account: testAccount, Region: testRegion},
		discovery: &fakes.FakeDiscovery{},
	}
}

// ports returns the importer ports wired to the fakes.
func (p *testPorts) ports() importer.Ports {
	return importer.Ports{
		Discovery: p.discovery,
		Bucket:    p.bucket,
		KMS:       p.kms,
		IAM:       p.iam,
		Dynamo:    p.dynamo,
		SSM:       p.ssm,
		Secrets:   p.secrets,
	}
}

// mutatingCalls returns every mutating call any fake recorded.
func (p *testPorts) mutatingCalls() []string {
	var calls []string
	for _, group := range [][]string{
		p.bucket.MutatingCalls(), p.kms.MutatingCalls(), p.iam.MutatingCalls(),
		p.dynamo.MutatingCalls(), p.ssm.MutatingCalls(), p.secrets.MutatingCalls(),
		p.discovery.MutatingCalls(),
	} {
		calls = append(calls, group...)
	}
	return calls
}

// resetCalls drops every recorded call, so a test can assert the audit itself
// issued no mutation after seeding.
func (p *testPorts) resetCalls() {
	p.bucket.Reset()
	p.kms.Reset()
	p.iam.Reset()
	p.dynamo.Reset()
	p.ssm.Reset()
	p.secrets.Reset()
	p.discovery.Reset()
}

// testConfigDocument is the minimal valid tofuops.yaml of the importer tests.
const testConfigDocument = `schema_version: 1
project: linia
account_id: "` + testAccount + `"
region: ` + testRegion + `
state:
  prefix: tofuops
envs: [dev]
github:
  org: Stone-IT-Cloud
  repo: linia
`

// testConfig loads that configuration.
func testConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg, err := config.LoadBytes([]byte(testConfigDocument), "tofuops.yaml")
	if err != nil {
		t.Fatalf("config.LoadBytes: %v", err)
	}
	return cfg
}

// testRepo writes hcl to <temp>/tf/main.tf and parses it with hclrepo.
func testRepo(t *testing.T, hcl string) *hclrepo.Repo {
	t.Helper()
	root := t.TempDir()
	tfDir := filepath.Join(root, "tf")
	if err := os.MkdirAll(tfDir, 0o750); err != nil {
		t.Fatalf("create tf dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tfDir, "main.tf"), []byte(hcl), 0o600); err != nil {
		t.Fatalf("write main.tf: %v", err)
	}
	repo, err := hclrepo.Load(root, "", "")
	if err != nil {
		t.Fatalf("hclrepo.Load: %v", err)
	}
	return repo
}

// liveOfType filters the live resources of one type.
func liveOfType(live []importer.LiveResource, resourceType string) []importer.LiveResource {
	var out []importer.LiveResource
	for _, resource := range live {
		if resource.Type == resourceType {
			out = append(out, resource)
		}
	}
	return out
}

// sameSet reports whether two string lists hold the same elements.
func sameSet(a, b []string) bool {
	left := slices.Clone(a)
	right := slices.Clone(b)
	slices.Sort(left)
	slices.Sort(right)
	return slices.Equal(left, right)
}

// bucketName is the bucket name the S3 fixtures use.
const bucketName = "www.example.com"

// testSitePolicyARN is the customer managed policy ARN of the fixtures.
func testSitePolicyARN() string {
	return "arn:aws:iam::" + testAccount + ":policy/site-policy"
}

// testSecretARN builds the ARN the fake Secrets Manager reports for a name.
func testSecretARN(name string) string {
	return "arn:aws:secretsmanager:" + testRegion + ":" + testAccount + ":secret:" + name
}

// keyID is the KMS key id of the fixtures.
const keyID = "key-1"

// apiID is the API Gateway v2 API id of the fixtures.
const apiID = "api1"

// topicARN is the SNS topic ARN of the fixtures.
const topicARN = "arn:aws:sns:" + testRegion + ":" + testAccount + ":site"

// queueURL is the SQS queue URL of the fixtures.
const queueURL = "https://sqs." + testRegion + ".amazonaws.com/" + testAccount + "/site"

// seedBucket seeds the fixture bucket in the test region.
func seedBucket(bucket *fakes.FakeBucket) {
	bucket.SeedBucket(bucketName, testRegion)
}

// seedAPI seeds the fixture API.
func seedAPI(discovery *fakes.FakeDiscovery) {
	discovery.APIs = []awsapi.NamedID{{ID: apiID, Name: "site"}}
}
