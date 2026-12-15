package check

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
)

const checkSentinel = "sentinel-value-do-not-print"

const secretsSSMDoc = "secrets:\n  kind: ssm\n  prefix: linia/tf\n"
const secretsGitHubDoc = "secrets:\n  kind: github\n"

func ssmFixture(t *testing.T, value string) *checkFixture {
	t.Helper()
	withWritableAudit(t)
	root := writeBaseRepo(t)
	cfg := loadCheckConfig(t, baseConfigDoc(secretsSSMDoc))
	fixture := newConvergedFixtureWith(t, root, cfg)
	fixture.ports.ssm.SeedParameter(awsapi.Parameter{
		Name:  "/linia/tf/dev",
		Value: value,
		Type:  awsapi.ParameterTypeSecureString,
	})
	fixture.ports.reset()
	return fixture
}

func TestSECChecksPassWithAValidSSMPayload(t *testing.T) {
	fixture := ssmFixture(t, `{"SENTRY_DSN":"`+checkSentinel+`"}`)
	for _, id := range []string{"SEC-001", "SEC-002", "SEC-004", "SEC-005"} {
		assertCheckPass(t, id, &fixture.env)
	}
}

func TestSEC001SecretSourceUnreachable(t *testing.T) {
	fixture := ssmFixture(t, `{"SENTRY_DSN":"`+checkSentinel+`"}`)
	fixture.ports.ssm.SetError("GetParameter", awsapi.ErrAccessDenied)

	finding := assertCheckFail(t, "SEC-001", &fixture.env, SeverityFail)
	if contains(finding.Observed, checkSentinel) {
		t.Error("SEC-001 finding leaked a payload value")
	}
}

func TestSEC002ComparesStoredKeysCaseInsensitively(t *testing.T) {
	fixture := ssmFixture(t, `{"sentry_dsn":"`+checkSentinel+`"}`)

	assertCheckPass(t, "SEC-002", &fixture.env)
}

func TestSEC005ComparesGitHubNamesCaseInsensitively(t *testing.T) {
	fixture := newGitHubCheckFixture(t, []string{"sentry_dsn"})

	assertCheckPass(t, "SEC-005", &fixture.env)
}

func TestSEC002SensitiveVariableMissing(t *testing.T) {
	fixture := ssmFixture(t, `{}`)

	finding := assertCheckFail(t, "SEC-002", &fixture.env, SeverityFail)
	if !contains(finding.Observed, "SENTRY_DSN") {
		t.Errorf("SEC-002 observed = %q, want the missing key named", finding.Observed)
	}
}

func TestSEC004StoredPayloadNotAnObject(t *testing.T) {
	fixture := ssmFixture(t, `["not-an-object"]`)

	assertCheckFail(t, "SEC-004", &fixture.env, SeverityFail)
}

func TestSEC004GitHubTokenMissing(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")
	withWritableAudit(t)
	cfg := loadCheckConfig(t, baseConfigDoc(secretsGitHubDoc))
	env := Env{Cfg: cfg, Ports: newFakePorts(), Env: "dev"}

	assertCheckFail(t, "SEC-004", &env, SeverityFail)
}

func TestSEC005StaleGitHubSecretWarning(t *testing.T) {
	fixture := newGitHubCheckFixture(t, []string{"SENTRY_DSN"})
	assertCheckPass(t, "SEC-005", &fixture.env)

	staleFixture := newGitHubCheckFixture(t, []string{"SENTRY_DSN", "STALE_KEY"})
	finding := assertCheckFail(t, "SEC-005", &staleFixture.env, SeverityWarn)
	if !contains(finding.Observed, "STALE_KEY") {
		t.Errorf("SEC-005 observed = %q, want STALE_KEY named", finding.Observed)
	}
}

func newGitHubCheckFixture(t *testing.T, names []string) *checkFixture {
	t.Helper()
	withWritableAudit(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		secrets := make([]map[string]string, 0, len(names))
		for _, name := range names {
			secrets = append(secrets, map[string]string{"name": name})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"secrets": secrets})
	}))
	t.Cleanup(server.Close)
	t.Setenv("GITHUB_API_URL", server.URL)
	t.Setenv("GITHUB_TOKEN", "test-token")
	t.Setenv("GH_TOKEN", "")
	root := writeBaseRepo(t)
	cfg := loadCheckConfig(t, baseConfigDoc(secretsGitHubDoc))
	repo, err := hclrepoLoad(root, cfg)
	if err != nil {
		t.Fatalf("load repo: %v", err)
	}
	ports := newFakePorts()
	env := Env{Cfg: cfg, Ports: ports, Repo: repo, RepoRoot: root, Env: "dev", TofuVersion: testTofuVersion}
	return &checkFixture{root: root, cfg: cfg, ports: ports, repo: repo, env: env}
}
