package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/audit"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/backend"
	"github.com/Stone-IT-Cloud/tofuops/internal/check"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

const cliCheckConfigDoc = `schema_version: 1
project: linia
account_id: "` + setupAccount + `"
region: ` + setupRegion + `
state:
  prefix: tofuops
envs: [dev]
github:
  org: Stone-IT-Cloud
  repo: linia
`

const cliCheckTwoEnvConfigDoc = `schema_version: 1
project: linia
account_id: "` + setupAccount + `"
region: ` + setupRegion + `
state:
  prefix: tofuops
envs: [dev, prod]
github:
  org: Stone-IT-Cloud
  repo: linia
`

type fakeCheckClients struct {
	sts    *fakes.FakeSTS
	bucket *fakes.FakeBucket
	kms    *fakes.FakeKMS
	iam    *fakes.FakeIAM
	dynamo *fakes.FakeDynamo
	ssm    *fakes.FakeSSM
	sm     *fakes.FakeSecretsManager
}

func newFakeCheckClients(account, region string) *fakeCheckClients {
	sts := &fakes.FakeSTS{}
	sts.SeedIdentity(awsapi.Identity{Account: account, ARN: setupHolder})
	return &fakeCheckClients{
		sts:    sts,
		bucket: &fakes.FakeBucket{},
		kms:    &fakes.FakeKMS{Account: account, Region: region},
		iam:    &fakes.FakeIAM{Account: account},
		dynamo: &fakes.FakeDynamo{Account: account, Region: region},
		ssm:    &fakes.FakeSSM{},
		sm:     &fakes.FakeSecretsManager{Account: account, Region: region},
	}
}

func (f *fakeCheckClients) STS() awsapi.STSAPI                       { return f.sts }
func (f *fakeCheckClients) Bucket() awsapi.BucketAPI                 { return f.bucket }
func (f *fakeCheckClients) KMS() awsapi.KMSAPI                       { return f.kms }
func (f *fakeCheckClients) IAM() awsapi.IAMAPI                       { return f.iam }
func (f *fakeCheckClients) Dynamo() awsapi.DynamoAPI                 { return f.dynamo }
func (f *fakeCheckClients) SSM() awsapi.SSMAPI                       { return f.ssm }
func (f *fakeCheckClients) SecretsManager() awsapi.SecretsManagerAPI { return f.sm }

func (f *fakeCheckClients) backendPorts() backend.Ports {
	return backend.Ports{STS: f.sts, Bucket: f.bucket, KMS: f.kms, IAM: f.iam, Dynamo: f.dynamo}
}

func (f *fakeCheckClients) mutatingCalls() []string {
	var calls []string
	for _, group := range [][]string{
		f.sts.MutatingCalls(), f.bucket.MutatingCalls(), f.kms.MutatingCalls(),
		f.iam.MutatingCalls(), f.dynamo.MutatingCalls(), f.ssm.MutatingCalls(), f.sm.MutatingCalls(),
	} {
		calls = append(calls, group...)
	}
	return calls
}

func withFakeCheckClients(t *testing.T, clients check.Ports) {
	t.Helper()
	previous := newCheckClients
	newCheckClients = func(context.Context, string) (check.Ports, error) { return clients, nil }
	t.Cleanup(func() { newCheckClients = previous })
}

type checkCLIFixture struct {
	root       string
	configPath string
	cfg        *config.Config
	clients    *fakeCheckClients
}

func newCheckCLIFixture(t *testing.T, configDoc string) *checkCLIFixture {
	t.Helper()
	root := t.TempDir()
	configPath := filepath.Join(root, "tofuops.yaml")
	mustWrite(t, configPath, configDoc)
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	t.Setenv(audit.EnvAuditLog, filepath.Join(t.TempDir(), "audit.jsonl"))
	clients := newFakeCheckClients(cfg.AccountID, cfg.Region)
	if _, err := backend.Run(context.Background(), cfg, backend.Options{Holder: setupHolder}, clients.backendPorts()); err != nil {
		t.Fatalf("backend.Run: %v", err)
	}
	for _, env := range cfg.Envs() {
		key := cfg.StateKey(env)
		clients.bucket.SeedObject(cfg.Bucket(), key, []byte("encrypted-one"))
		clients.bucket.SeedObject(cfg.Bucket(), key, []byte("encrypted-two"))
	}
	clients.resetAll()
	withFakeCheckClients(t, clients)
	return &checkCLIFixture{root: root, configPath: configPath, cfg: cfg, clients: clients}
}

func (f *fakeCheckClients) resetAll() {
	f.sts.Reset()
	f.bucket.Reset()
	f.kms.Reset()
	f.iam.Reset()
	f.dynamo.Reset()
	f.ssm.Reset()
	f.sm.Reset()
}

func driftVersioningAndRotation(t *testing.T, fixture *checkCLIFixture) {
	t.Helper()
	fixture.clients.bucket.SeedVersioning(fixture.cfg.Bucket(), awsapi.VersioningSuspended)
	keyID, err := fixture.clients.kms.GetAlias(context.Background(), fixture.cfg.KMSAliasARN("dev"))
	if err != nil {
		t.Fatalf("GetAlias: %v", err)
	}
	fixture.clients.kms.SeedKeyRotation(keyID, false)
	fixture.clients.resetAll()
}

func assertNoMutatingCheckCalls(t *testing.T, fixture *checkCLIFixture) {
	t.Helper()
	if calls := fixture.clients.mutatingCalls(); len(calls) != 0 {
		t.Errorf("check issued mutating calls %v, want none", calls)
	}
}

func TestCheckS1ReportsVersioningAndRotationFailures(t *testing.T) {
	fixture := newCheckCLIFixture(t, cliCheckConfigDoc)
	driftVersioningAndRotation(t, fixture)

	code, stdout, stderr := runCLI(t, "check", "--config", fixture.configPath)

	if code != exitcode.Findings {
		t.Fatalf("exit = %d, want %d (stderr: %s)", code, exitcode.Findings, stderr)
	}
	for _, want := range []string{"[FAIL] BK-002", "[FAIL] KM-002", "observed:", "expected:", "fix:", "2 fail,"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q, want %q", stdout, want)
		}
	}
	assertNoMutatingCheckCalls(t, fixture)
}

func TestCheckS2ConvergedBackendExitsZero(t *testing.T) {
	fixture := newCheckCLIFixture(t, cliCheckConfigDoc)

	code, stdout, stderr := runCLI(t, "check", "--config", fixture.configPath, "--json")

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	doc := readJSONDocument(t, stdout)
	summary, ok := doc["summary"].(map[string]any)
	if !ok || summary["fail"] != float64(0) {
		t.Errorf("summary = %v, want fail 0", doc["summary"])
	}
	findings, ok := doc["findings"].([]any)
	if !ok || len(findings) == 0 {
		t.Fatalf("findings = %v, want the REPO-000 info marker", doc["findings"])
	}
	for _, raw := range findings {
		finding, ok := raw.(map[string]any)
		if ok && finding["severity"] == "FAIL" {
			t.Errorf("converged run reported a FAIL: %v", finding)
		}
	}
	assertNoMutatingCheckCalls(t, fixture)
}

func TestCheckS3JSONDocumentShape(t *testing.T) {
	fixture := newCheckCLIFixture(t, cliCheckConfigDoc)
	driftVersioningAndRotation(t, fixture)

	code, stdout, stderr := runCLI(t, "check", "--config", fixture.configPath, "--json")

	if code != exitcode.Findings {
		t.Fatalf("exit = %d, want %d (stderr: %s)", code, exitcode.Findings, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	doc := readJSONDocument(t, stdout)
	assertCheckDocumentHeader(t, doc)
	assertCheckDocumentSummary(t, doc)
	assertCheckFindingFields(t, doc)
	assertNoMutatingCheckCalls(t, fixture)
}

func assertCheckDocumentHeader(t *testing.T, doc map[string]any) {
	t.Helper()
	if doc["schema_version"] != float64(1) || doc["project"] != "linia" ||
		doc["account"] != setupAccount || doc["region"] != setupRegion {
		t.Errorf("document header = %v", doc)
	}
}

func assertCheckDocumentSummary(t *testing.T, doc map[string]any) {
	t.Helper()
	summary, ok := doc["summary"].(map[string]any)
	if !ok || summary["fail"] != float64(2) || summary["warn"] == nil || summary["info"] == nil {
		t.Errorf("summary = %v, want fail 2 and all three counters", doc["summary"])
	}
}

func assertCheckFindingFields(t *testing.T, doc map[string]any) {
	t.Helper()
	findings, ok := doc["findings"].([]any)
	if !ok || len(findings) == 0 {
		t.Fatalf("findings = %v, want findings", doc["findings"])
	}
	for _, raw := range findings {
		finding, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("finding is not an object: %v", raw)
		}
		for _, field := range []string{"id", "severity", "resource", "observed", "expected", "remediation"} {
			if _, present := finding[field]; !present {
				t.Errorf("finding is missing %q: %v", field, finding)
			}
		}
	}
}

func TestCheckS8EnvScopingAndSentinelSecrets(t *testing.T) {
	t.Run("env scoping", func(t *testing.T) {
		fixture := newCheckCLIFixture(t, cliCheckTwoEnvConfigDoc)
		prodKey, err := fixture.clients.kms.GetAlias(context.Background(), fixture.cfg.KMSAliasARN("prod"))
		if err != nil {
			t.Fatalf("GetAlias: %v", err)
		}
		fixture.clients.kms.SeedKeyRotation(prodKey, false)
		fixture.clients.resetAll()

		code, stdout, stderr := runCLI(t, "check", "--config", fixture.configPath, "--env", "dev", "--json")
		if code != exitcode.OK {
			t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
		}
		if strings.Contains(stdout, "prod") {
			t.Errorf("--env dev output mentions prod: %s", stdout)
		}
		assertNoMutatingCheckCalls(t, fixture)

		code, allOut, stderr := runCLI(t, "check", "--config", fixture.configPath, "--json")
		if code != exitcode.Findings || !strings.Contains(allOut, `"KM-002"`) || !strings.Contains(allOut, "prod") {
			t.Errorf("full run exit = %d, output = %s, stderr = %s; want KM-002 for prod", code, allOut, stderr)
		}
	})

	t.Run("secrets sentinel absent", func(t *testing.T) {
		root, configPath, _ := secretsRepo(t, secretsSSMBlock)
		clients := newFakeCheckClients("123456789012", "us-east-1")
		clients.ssm.SeedParameter(awsapi.Parameter{
			Name:  "/linia/tf/dev",
			Value: `{"SENTRY_DSN":"` + cliSentinel + `"}`,
			Type:  awsapi.ParameterTypeSecureString,
		})
		withFakeCheckClients(t, clients)
		withFakeRunExec(t, &runFakeExec{t: t})

		for _, extra := range [][]string{{}, {"--json"}} {
			args := append([]string{"check", "--config", configPath, "--repo", root, "--secrets", "--env", "dev"}, extra...)
			_, stdout, stderr := runCLI(t, args...)
			if strings.Contains(stdout+stderr, cliSentinel) {
				t.Errorf("check %v leaked the sentinel value", extra)
			}
		}
		if calls := clients.mutatingCalls(); len(calls) != 0 {
			t.Errorf("secrets check issued mutating calls %v, want none", calls)
		}
	})
}

func TestCheckListNeedsNoConfigOrAWS(t *testing.T) {
	t.Chdir(t.TempDir())
	called := false
	previous := newCheckClients
	newCheckClients = func(context.Context, string) (check.Ports, error) {
		called = true
		return nil, exitcode.AWSf("AWS client must not be built for --list")
	}
	t.Cleanup(func() { newCheckClients = previous })

	code, stdout, stderr := runCLI(t, "check", "--list", "--markdown")
	if code != exitcode.OK || stderr != "" {
		t.Fatalf("exit = %d, stderr = %q; want exit 0 and no stderr", code, stderr)
	}
	if called {
		t.Error("--list built an AWS client")
	}
	if stdout != check.RenderMarkdown() {
		t.Error("--list --markdown output differs from RenderMarkdown()")
	}
	docs, err := os.ReadFile(filepath.Join("..", "..", "docs", "user", "checks.md")) //nolint:gosec // test reads the repository document.
	if err == nil && string(docs) != stdout {
		t.Error("--list --markdown output differs from docs/user/checks.md")
	}

	code, plain, stderr := runCLI(t, "check", "--list")
	if code != exitcode.OK || stderr != "" || !strings.Contains(plain, "SEVERITY") || !strings.Contains(plain, "AWS-001") {
		t.Errorf("--list exit = %d, stdout = %q, stderr = %q", code, plain, stderr)
	}
	if called {
		t.Error("--list built an AWS client")
	}
}

func TestCheckMissingConfigExitsTwo(t *testing.T) {
	code, stdout, stderr := runCLI(t, "check", "--config", filepath.Join(t.TempDir(), "missing.yaml"))

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d (stderr: %s)", code, exitcode.Usage, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if stderr == "" {
		t.Error("stderr is empty, want the config error")
	}
}

func TestCheckFlagsAreDeclared(t *testing.T) {
	want := []string{"config", "drift", "env", "json", "list", "markdown", "repo", "secrets"}
	if got := FlagNames("check"); !slices.Equal(got, want) {
		t.Errorf("FlagNames(check) = %v, want %v", got, want)
	}
}
