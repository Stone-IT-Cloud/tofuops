package check

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/audit"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/backend"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/hclrepo"
	"github.com/Stone-IT-Cloud/tofuops/internal/precommit"
)

const (
	testAccount     = "454334563305"
	testRegion      = "us-east-1"
	testProject     = "linia"
	testBucket      = "linia-tfstate-454334563305"
	testHolder      = "arn:aws:iam::454334563305:role/tofuops-check"
	testStateKey    = "tofuops/dev/terraform.tfstate"
	testDevLockKey  = testStateKey + ".tflock"
	testTofuVersion = "1.14.2"
)

// fakePorts satisfies Ports with the in-memory fakes of internal/awsapi.
type fakePorts struct {
	sts    *fakes.FakeSTS
	bucket *fakes.FakeBucket
	kms    *fakes.FakeKMS
	iam    *fakes.FakeIAM
	dynamo *fakes.FakeDynamo
	ssm    *fakes.FakeSSM
	sm     *fakes.FakeSecretsManager
}

func newFakePorts() *fakePorts {
	ports := &fakePorts{
		sts:    &fakes.FakeSTS{},
		bucket: &fakes.FakeBucket{},
		kms:    &fakes.FakeKMS{Account: testAccount, Region: testRegion},
		iam:    &fakes.FakeIAM{Account: testAccount},
		dynamo: &fakes.FakeDynamo{Account: testAccount, Region: testRegion},
		ssm:    &fakes.FakeSSM{},
		sm:     &fakes.FakeSecretsManager{Account: testAccount, Region: testRegion},
	}
	ports.sts.SeedIdentity(awsapi.Identity{Account: testAccount, ARN: testHolder})
	return ports
}

func (f *fakePorts) STS() awsapi.STSAPI                       { return f.sts }
func (f *fakePorts) Bucket() awsapi.BucketAPI                 { return f.bucket }
func (f *fakePorts) KMS() awsapi.KMSAPI                       { return f.kms }
func (f *fakePorts) IAM() awsapi.IAMAPI                       { return f.iam }
func (f *fakePorts) Dynamo() awsapi.DynamoAPI                 { return f.dynamo }
func (f *fakePorts) SSM() awsapi.SSMAPI                       { return f.ssm }
func (f *fakePorts) SecretsManager() awsapi.SecretsManagerAPI { return f.sm }

func (f *fakePorts) backendPorts() backend.Ports {
	return backend.Ports{STS: f.sts, Bucket: f.bucket, KMS: f.kms, IAM: f.iam, Dynamo: f.dynamo}
}

func (f *fakePorts) reset() {
	f.sts.Reset()
	f.bucket.Reset()
	f.kms.Reset()
	f.iam.Reset()
	f.dynamo.Reset()
	f.ssm.Reset()
	f.sm.Reset()
}

func (f *fakePorts) mutatingCalls() []string {
	var calls []string
	for _, callsOf := range [][]string{
		f.sts.MutatingCalls(),
		f.bucket.MutatingCalls(),
		f.kms.MutatingCalls(),
		f.iam.MutatingCalls(),
		f.dynamo.MutatingCalls(),
		f.ssm.MutatingCalls(),
		f.sm.MutatingCalls(),
	} {
		calls = append(calls, callsOf...)
	}
	return calls
}

func baseConfigDoc(extra string) string {
	return `schema_version: 1
project: ` + testProject + `
account_id: "` + testAccount + `"
region: ` + testRegion + `
state:
  prefix: tofuops
envs: [dev]
github:
  org: Stone-IT-Cloud
  repo: linia
` + extra
}

func loadCheckConfig(t *testing.T, doc string) *config.Config {
	t.Helper()
	cfg, err := config.LoadBytes([]byte(doc), "tofuops.yaml")
	if err != nil {
		t.Fatalf("LoadBytes: %v", err)
	}
	return cfg
}

func hclrepoLoad(root string, cfg *config.Config) (*hclrepo.Repo, error) {
	return hclrepo.Load(root, cfg.Repo.TFDir, cfg.Repo.TFVarsDir)
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil { //nolint:gosec // test fixture path.
		t.Fatalf("write %s: %v", path, err)
	}
}

const baseMainTF = `terraform {
  required_version = ">= 1.13.0"

  backend "s3" {
    bucket               = "` + testBucket + `"
    key                  = "terraform.tfstate"
    region               = "` + testRegion + `"
    workspace_key_prefix = "tofuops"
    use_lockfile         = true
    encrypt              = true
  }

  encryption {
    state {
      method = "aws_kms"
    }
    plan {
      method = "aws_kms"
    }
  }
}
`

const baseVariablesTF = `variable "SENTRY_DSN" {
  type      = string
  sensitive = true
}
`

func writeBaseRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "tf", "main.tf"), baseMainTF)
	mustWrite(t, filepath.Join(root, "tf", "variables.tf"), baseVariablesTF)
	mustWrite(t, filepath.Join(root, "tf", "envs", "dev.tfvars"), "stack = \"dev\"\n")
	mustWrite(t, filepath.Join(root, ".gitignore"), "*.tfstate\n*.tfplan\n*.auto.tfvars\n")
	mustWrite(t, filepath.Join(root, "tf", ".terraform.lock.hcl"),
		"provider \"registry.opentofu.org/hashicorp/aws\" {\n  version = \"5.100.0\"\n}\n")
	rendered, err := precommit.Render(precommit.RenderOptions{})
	if err != nil {
		t.Fatalf("render pre-commit template: %v", err)
	}
	mustWrite(t, filepath.Join(root, ".pre-commit-config.yaml"), string(rendered))
	return root
}

func withWritableAudit(t *testing.T) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	t.Setenv(audit.EnvAuditLog, path)
}

func seedTwoStateVersions(t *testing.T, bucket *fakes.FakeBucket, cfg *config.Config, env string) {
	t.Helper()
	key := cfg.StateKey(env)
	bucket.SeedObject(cfg.Bucket(), key, []byte("encrypted-state-version-one"))
	bucket.SeedObject(cfg.Bucket(), key, []byte("encrypted-state-version-two"))
}

type checkFixture struct {
	root  string
	cfg   *config.Config
	ports *fakePorts
	repo  *hclrepo.Repo
	env   Env
}

func newConvergedFixture(t *testing.T) *checkFixture {
	t.Helper()
	withWritableAudit(t)
	root := writeBaseRepo(t)
	cfg := loadCheckConfig(t, baseConfigDoc(""))
	return newConvergedFixtureWith(t, root, cfg)
}

func newConvergedFixtureWith(t *testing.T, root string, cfg *config.Config) *checkFixture {
	t.Helper()
	fixture := newBareFixtureWith(t, root, cfg)
	for _, name := range cfg.Envs() {
		seedTwoStateVersions(t, fixture.ports.bucket, cfg, name)
	}
	fixture.ports.reset()
	return fixture
}

func newBareFixture(t *testing.T) *checkFixture {
	t.Helper()
	withWritableAudit(t)
	return newBareFixtureWith(t, writeBaseRepo(t), loadCheckConfig(t, baseConfigDoc("")))
}

func newBareFixtureWith(t *testing.T, root string, cfg *config.Config) *checkFixture {
	t.Helper()
	ports := newFakePorts()
	if _, err := backend.Run(context.Background(), cfg, backend.Options{Holder: testHolder}, ports.backendPorts()); err != nil {
		t.Fatalf("backend.Run: %v", err)
	}
	ports.reset()
	repo, err := hclrepo.Load(root, cfg.Repo.TFDir, cfg.Repo.TFVarsDir)
	if err != nil {
		t.Fatalf("hclrepo.Load: %v", err)
	}
	env := Env{
		Cfg:         cfg,
		Ports:       ports,
		Repo:        repo,
		RepoRoot:    root,
		Env:         "dev",
		TofuVersion: testTofuVersion,
	}
	return &checkFixture{root: root, cfg: cfg, ports: ports, repo: repo, env: env}
}

func lookupCheck(t *testing.T, id string) Check {
	t.Helper()
	for _, c := range Catalog() {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("check %s is not in the catalogue", id)
	return Check{}
}

func runCheck(t *testing.T, id string, env *Env) *Finding {
	t.Helper()
	return lookupCheck(t, id).Run(context.Background(), env)
}

func assertCheckPass(t *testing.T, id string, env *Env) {
	t.Helper()
	if finding := runCheck(t, id, env); finding != nil {
		t.Errorf("%s = %+v, want no finding", id, *finding)
	}
}

func assertCheckFail(t *testing.T, id string, env *Env, severity string) *Finding {
	t.Helper()
	finding := runCheck(t, id, env)
	if finding == nil {
		t.Fatalf("%s = nil, want a %s finding", id, severity)
	}
	if finding.ID != id {
		t.Errorf("finding ID = %q, want %q", finding.ID, id)
	}
	if finding.Severity != severity {
		t.Errorf("finding severity = %q, want %q", finding.Severity, severity)
	}
	if finding.Resource == "" || finding.Observed == "" || finding.Expected == "" || finding.Remediation == "" {
		t.Errorf("finding %s has an empty field: %+v", id, *finding)
	}
	return finding
}
