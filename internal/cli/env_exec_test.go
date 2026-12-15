package cli

import (
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

func requirePOSIXShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the env exec tests run a POSIX shell")
	}
}

func TestEnvExecSetsThePayloadEnvironmentAndDropsInheritedTFVars(t *testing.T) {
	requirePOSIXShell(t)
	root, configPath, auditPath := secretsRepo(t, secretsSSMBlock)
	fake := &fakes.FakeSSM{}
	fake.SeedParameter(awsapi.Parameter{
		Name:  ssmEntryDev,
		Value: `{"SENTRY_DSN":"` + cliSentinel + `","GRAFANA_URL":"https://grafana.test"}`,
		Type:  awsapi.ParameterTypeSecureString,
	})
	withFakeSecretClients(t, fakeSecretClients{ssm: fake})
	t.Setenv("TF_VAR_STALE", "inherited")

	code, stdout, stderr := runCLI(t, "env", "exec", "--env", "dev", "--config", configPath,
		"--repo", root, "--", "env")

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	for _, want := range []string{"TF_VAR_SENTRY_DSN=" + cliSentinel, "TF_VAR_GRAFANA_URL=https://grafana.test"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("child environment does not contain %q", want)
		}
	}
	if strings.Contains(stdout, "TF_VAR_STALE") {
		t.Error("child environment kept the inherited TF_VAR_STALE")
	}
	assertNoSentinel(t, "stderr", stderr)
	assertNoSentinel(t, "audit log", readFileText(t, auditPath))
	records := readAuditRecords(t, auditPath)
	if len(records) != 1 {
		t.Fatalf("audit records = %d, want 1", len(records))
	}
	if records[0].Command != "env exec" || records[0].Env != "dev" || records[0].Store != "ssm" || records[0].Result != "ok" {
		t.Errorf("audit record = %+v, want a successful env exec on ssm", records[0])
	}
}

func TestEnvExecCanonicalizesALegacyUppercasePayload(t *testing.T) {
	requirePOSIXShell(t)
	root, configPath, _ := lowercaseSecretsRepo(t, secretsSSMBlock)
	fake := &fakes.FakeSSM{}
	fake.SeedParameter(awsapi.Parameter{
		Name:  ssmEntryDev,
		Value: `{"SENTRY_DSN":"` + cliSentinel + `","GRAFANA_URL":"https://grafana.test"}`,
		Type:  awsapi.ParameterTypeSecureString,
	})
	withFakeSecretClients(t, fakeSecretClients{ssm: fake})

	code, stdout, stderr := runCLI(t, "env", "exec", "--env", "dev", "--config", configPath,
		"--repo", root, "--", "env")

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	for _, want := range []string{"TF_VAR_sentry_dsn=" + cliSentinel, "TF_VAR_grafana_url=https://grafana.test"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("child environment does not contain %q", want)
		}
	}
	for _, forbidden := range []string{"TF_VAR_SENTRY_DSN=", "TF_VAR_GRAFANA_URL="} {
		if strings.Contains(stdout, forbidden) {
			t.Errorf("child environment kept uppercase %q", forbidden)
		}
	}
}

func TestEnvExecPropagatesTheChildExitCode(t *testing.T) {
	requirePOSIXShell(t)
	root, configPath, auditPath := secretsRepo(t, secretsSSMBlock)
	fake := &fakes.FakeSSM{}
	fake.SeedParameter(awsapi.Parameter{Name: ssmEntryDev, Value: `{"SENTRY_DSN":"value-one"}`, Type: awsapi.ParameterTypeSecureString})
	withFakeSecretClients(t, fakeSecretClients{ssm: fake})

	code, _, stderr := runCLI(t, "env", "exec", "--env", "dev", "--config", configPath,
		"--repo", root, "--", "sh", "-c", "exit 7")

	if code != 7 {
		t.Fatalf("exit = %d, want the child's 7 (stderr: %s)", code, stderr)
	}
	records := readAuditRecords(t, auditPath)
	if len(records) != 1 || records[0].ExitCode != 7 || records[0].Result != "error" {
		t.Errorf("audit records = %+v, want one record with exit_code 7", records)
	}
}

func TestEnvExecSpawnFailureExitsFour(t *testing.T) {
	root, configPath, _ := secretsRepo(t, secretsSSMBlock)
	fake := &fakes.FakeSSM{}
	fake.SeedParameter(awsapi.Parameter{Name: ssmEntryDev, Value: `{"SENTRY_DSN":"value-one"}`, Type: awsapi.ParameterTypeSecureString})
	withFakeSecretClients(t, fakeSecretClients{ssm: fake})

	code, _, stderr := runCLI(t, "env", "exec", "--env", "dev", "--config", configPath,
		"--repo", root, "--", "tofuops-no-such-command-xyz")

	if code != exitcode.AWS {
		t.Fatalf("exit = %d, want %d (stderr: %s)", code, exitcode.AWS, stderr)
	}
	if stderr == "" {
		t.Error("stderr is empty, want the spawn failure")
	}
}

func TestEnvExecFlagValidation(t *testing.T) {
	root, configPath, _ := secretsRepo(t, secretsSSMBlock)
	withFakeSecretClients(t, fakeSecretClients{ssm: &fakes.FakeSSM{}})

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"missing env", []string{"env", "exec", "--config", configPath, "--repo", root, "--", "env"}, "requires --env"},
		{"missing config", []string{"env", "exec", "--env", "dev", "--repo", root, "--", "env"}, "requires --config"},
		{"missing command", []string{"env", "exec", "--env", "dev", "--config", configPath, "--repo", root}, "requires a command after --"},
		{"unknown environment", []string{"env", "exec", "--env", "staging", "--config", configPath, "--repo", root, "--", "env"}, "is not configured"},
	}
	for _, tc := range cases {
		code, _, stderr := runCLI(t, tc.args...)
		if code != exitcode.Usage {
			t.Errorf("%s: exit = %d, want %d", tc.name, code, exitcode.Usage)
		}
		if !strings.Contains(stderr, tc.want) {
			t.Errorf("%s: stderr = %q, want it to contain %q", tc.name, stderr, tc.want)
		}
	}
}

func TestEnvExecCannotReadGitHubSecrets(t *testing.T) {
	root, configPath, _ := secretsRepo(t, secretsGitHub)
	t.Setenv("GITHUB_TOKEN", "test-auth-value")

	code, _, stderr := runCLI(t, "env", "exec", "--env", "dev", "--config", configPath,
		"--repo", root, "--", "env")

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d", code, exitcode.Usage)
	}
	if !strings.Contains(stderr, "github") {
		t.Errorf("stderr = %q, want it to name the github store", stderr)
	}
}

func TestEnvExecReadDeniedExitsTwo(t *testing.T) {
	root, configPath, _ := secretsRepo(t, secretsSSMBlock)
	fake := &fakes.FakeSSM{}
	fake.SetError("GetParameter", awsapi.ErrAccessDenied)
	withFakeSecretClients(t, fakeSecretClients{ssm: fake})

	code, _, stderr := runCLI(t, "env", "exec", "--env", "dev", "--config", configPath,
		"--repo", root, "--", "env")

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d", code, exitcode.Usage)
	}
	if !strings.Contains(stderr, "read permission is missing") {
		t.Errorf("stderr = %q, want it to state that read permission is missing", stderr)
	}
}

func TestEnvExecReportsAMissingPayload(t *testing.T) {
	root, configPath, _ := secretsRepo(t, secretsSSMBlock)
	withFakeSecretClients(t, fakeSecretClients{ssm: &fakes.FakeSSM{}})

	code, _, stderr := runCLI(t, "env", "exec", "--env", "dev", "--config", configPath,
		"--repo", root, "--", "env")

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d", code, exitcode.Usage)
	}
	if !strings.Contains(stderr, ssmEntryDev) {
		t.Errorf("stderr = %q, want it to name the entry", stderr)
	}
}

func TestEnvExecRecordsTheRealExitCodeWhenTheStoreFails(t *testing.T) {
	root, configPath, auditPath := secretsRepo(t, secretsSSMBlock)
	fake := &fakes.FakeSSM{}
	fake.SetError("GetParameter", errors.New("throttled by the service"))
	withFakeSecretClients(t, fakeSecretClients{ssm: fake})

	code, _, _ := runCLI(t, "env", "exec", "--env", "dev", "--config", configPath,
		"--repo", root, "--", "env")

	if code != exitcode.AWS {
		t.Fatalf("exit = %d, want %d for a store failure that is not a permission problem", code, exitcode.AWS)
	}
	records := readAuditRecords(t, auditPath)
	if len(records) != 1 {
		t.Fatalf("audit records = %d, want 1", len(records))
	}
	if records[0].ExitCode != code {
		t.Errorf("audit exit_code = %d, want the process exit code %d", records[0].ExitCode, code)
	}
}
