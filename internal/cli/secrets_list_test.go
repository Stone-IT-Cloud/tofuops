package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

func TestSecretsListTextAndJSONPrintKeyNamesOnly(t *testing.T) {
	_, configPath, auditPath := secretsRepo(t, secretsSMBlock)
	fake := &fakes.FakeSecretsManager{}
	fake.SeedSecret(smEntryDev, `{"SENTRY_DSN":"`+cliSentinel+`","GRAFANA_AUTH":"`+cliSentinel+`2"}`)
	withFakeSecretClients(t, fakeSecretClients{sm: fake})

	code, stdout, stderr := runCLI(t, "secrets", "list", "--env", "dev", "--config", configPath)

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if want := "store=sm entry=linia/tf/dev keys=GRAFANA_AUTH,SENTRY_DSN\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if calls := fake.MutatingCalls(); len(calls) != 0 {
		t.Errorf("secrets list issued mutating calls %v, want none", calls)
	}
	assertNoSentinel(t, "stdout", stdout)
	assertNoSentinel(t, "audit log", readFileText(t, auditPath))

	code, stdout, stderr = runCLI(t, "secrets", "list", "--env", "dev", "--config", configPath, "--json")
	if code != exitcode.OK {
		t.Fatalf("json exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	want := `{"schema_version":1,"env":"dev","store":"sm","entry":"linia/tf/dev","keys":["GRAFANA_AUTH","SENTRY_DSN"]}` + "\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	records := readAuditRecords(t, auditPath)
	if len(records) != 2 {
		t.Fatalf("audit records = %d, want 2", len(records))
	}
	record := records[0]
	if record.Command != "secrets list" || record.Store != "sm" || record.Entry != smEntryDev {
		t.Errorf("audit record = %+v, want secrets list on sm", record)
	}
	if !slices.Equal(record.Keys, []string{"GRAFANA_AUTH", "SENTRY_DSN"}) {
		t.Errorf("audit keys = %v, want the listed key names", record.Keys)
	}
}

func TestSecretsListOfAnAbsentEntryIsEmpty(t *testing.T) {
	_, configPath, _ := secretsRepo(t, secretsSSMBlock)
	withFakeSecretClients(t, fakeSecretClients{ssm: &fakes.FakeSSM{}})

	code, stdout, stderr := runCLI(t, "secrets", "list", "--env", "dev", "--config", configPath)

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if want := "store=ssm entry=/linia/tf/dev keys=\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

func TestSecretsListGitHubNamesOnly(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/Stone-IT-Cloud/tofuops/environments/dev/secrets" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"secrets": []map[string]string{
			{"name": "SENTRY_DSN"}, {"name": "GRAFANA_AUTH"},
		}})
	}))
	t.Cleanup(server.Close)
	t.Setenv("GITHUB_API_URL", server.URL)
	t.Setenv("GITHUB_TOKEN", cliSentinel)
	_, configPath, _ := secretsRepo(t, secretsGitHub)

	code, stdout, stderr := runCLI(t, "secrets", "list", "--env", "dev", "--config", configPath)

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if want := "store=github entry=dev keys=GRAFANA_AUTH,SENTRY_DSN\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

func TestSecretsListWithoutAStoreExitsTwo(t *testing.T) {
	_, configPath, _ := secretsRepo(t, "")

	code, _, stderr := runCLI(t, "secrets", "list", "--env", "dev", "--config", configPath)

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d", code, exitcode.Usage)
	}
	if !strings.Contains(stderr, "secrets.kind") {
		t.Errorf("stderr = %q, want it to name secrets.kind", stderr)
	}
}

func TestSecretsListReadDeniedExitsFour(t *testing.T) {
	_, configPath, _ := secretsRepo(t, secretsSSMBlock)
	fake := &fakes.FakeSSM{}
	fake.SetError("GetParameter", awsapi.ErrAccessDenied)
	withFakeSecretClients(t, fakeSecretClients{ssm: fake})

	code, _, stderr := runCLI(t, "secrets", "list", "--env", "dev", "--config", configPath)

	if code != exitcode.AWS {
		t.Fatalf("exit = %d, want %d", code, exitcode.AWS)
	}
	if !strings.Contains(stderr, "read permission is missing") {
		t.Errorf("stderr = %q, want it to state that read permission is missing", stderr)
	}
}

func TestSecretsListNeedsAnEnvironment(t *testing.T) {
	_, configPath, _ := secretsRepo(t, secretsSSMBlock)

	code, _, stderr := runCLI(t, "secrets", "list", "--config", configPath)

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d", code, exitcode.Usage)
	}
	if !strings.Contains(stderr, "secrets list requires --env") {
		t.Errorf("stderr = %q, want the missing --env message", stderr)
	}
}
