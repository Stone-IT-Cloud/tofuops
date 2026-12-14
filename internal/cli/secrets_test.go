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
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/vault"
)

const (
	cliSentinel     = "sentinel-value-do-not-print"
	secretsSSMBlock = "secrets:\n  kind: ssm\n  prefix: linia/tf\n"
	secretsSMBlock  = "secrets:\n  kind: sm\n  prefix: linia/tf\n"
	secretsGitHub   = "secrets:\n  kind: github\n"
	ssmEntryDev     = "/linia/tf/dev"
	smEntryDev      = "linia/tf/dev"
)

// fakeSecretClients satisfies vault.Clients with the in-memory fakes.
type fakeSecretClients struct {
	ssm *fakes.FakeSSM
	sm  *fakes.FakeSecretsManager
}

func (f fakeSecretClients) SSM() awsapi.SSMAPI                       { return f.ssm }
func (f fakeSecretClients) SecretsManager() awsapi.SecretsManagerAPI { return f.sm }

func withFakeSecretClients(t *testing.T, clients fakeSecretClients) {
	t.Helper()
	previous := newAWSClients
	newAWSClients = func(context.Context, string) (vault.Clients, error) { return clients, nil }
	t.Cleanup(func() { newAWSClients = previous })
}

// secretsRepo writes an OpenTofu repository with three sensitive variables and a
// tofuops.yaml carrying the given secrets block.
func secretsRepo(t *testing.T, secretsBlock string) (root, configPath, auditPath string) {
	t.Helper()
	root = t.TempDir()
	mustWrite(t, filepath.Join(root, "tf", "main.tf"), "terraform {\n  required_version = \">= 1.13.0\"\n}\n")
	mustWrite(t, filepath.Join(root, "tf", "variables.tf"), `variable "LAMBDA_MEMORY_SIZE" {
  type    = number
  default = 512
}

variable "SENTRY_DSN" {
  type      = string
  sensitive = true
}

variable "GRAFANA_AUTH" {
  type      = string
  sensitive = true
}

variable "GRAFANA_URL" {
  type      = string
  sensitive = true
}
`)
	document := `schema_version: 1
project: tofuops
account_id: "123456789012"
region: us-east-1
state:
  prefix: tofuops
envs: [dev, prod]
github:
  org: Stone-IT-Cloud
  repo: tofuops
` + secretsBlock
	configPath = filepath.Join(root, "tofuops.yaml")
	mustWrite(t, configPath, document)
	auditPath = filepath.Join(t.TempDir(), "audit.jsonl")
	t.Setenv(audit.EnvAuditLog, auditPath)
	return root, configPath, auditPath
}

func writePayloadFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "payload.json")
	mustWrite(t, path, content)
	return path
}

func readAuditRecords(t *testing.T, path string) []audit.Record {
	t.Helper()
	writer, err := audit.NewWriter(path)
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	records, err := writer.ReadLast(0)
	if err != nil {
		t.Fatalf("ReadLast: %v", err)
	}
	return records
}

func readFileText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // test reads the audit log it configured.
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func assertNoSentinel(t *testing.T, label, text string) {
	t.Helper()
	if strings.Contains(text, cliSentinel) {
		t.Errorf("%s leaked a payload value", label)
	}
}

func TestSecretsAddDryRunReportsActionsAndWritesNothing(t *testing.T) {
	root, configPath, auditPath := secretsRepo(t, secretsSSMBlock)
	fake := &fakes.FakeSSM{}
	fake.SeedParameter(awsapi.Parameter{
		Name:  ssmEntryDev,
		Value: `{"GRAFANA_URL":"https://grafana.test"}`,
		Type:  awsapi.ParameterTypeSecureString,
	})
	withFakeSecretClients(t, fakeSecretClients{ssm: fake})
	payloadPath := writePayloadFile(t, `{"SENTRY_DSN":"`+cliSentinel+`","GRAFANA_URL":"https://grafana.test"}`)

	code, stdout, stderr := runCLI(t, "secrets", "add", "--env", "dev", "--config", configPath,
		"--repo", root, "--from-file", payloadPath, "--dry-run")

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	want := "store=ssm entry=/linia/tf/dev env=dev\nunchanged GRAFANA_URL\nadded SENTRY_DSN\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if calls := fake.MutatingCalls(); len(calls) != 0 {
		t.Errorf("dry-run wrote %v, want nothing", calls)
	}
	assertNoSentinel(t, "stdout", stdout)
	assertNoSentinel(t, "stderr", stderr)
	assertNoSentinel(t, "audit log", readFileText(t, auditPath))
}

// assertSSMMergedStored proves exactly one SecureString write landed at the
// entry and that the stored payload still holds the untouched key.
func assertSSMMergedStored(t *testing.T, fake *fakes.FakeSSM) {
	t.Helper()
	puts := 0
	for _, call := range fake.MutatingCalls() {
		if call == "PutParameter "+ssmEntryDev {
			puts++
		}
	}
	if puts != 1 {
		t.Errorf("PutParameter calls = %d, want exactly 1", puts)
	}
	stored, err := fake.GetParameter(context.Background(), ssmEntryDev)
	if err != nil {
		t.Fatalf("GetParameter: %v", err)
	}
	if stored.Type != awsapi.ParameterTypeSecureString {
		t.Errorf("stored type = %q, want SecureString", stored.Type)
	}
	decoded, err := vault.ParseJSON([]byte(stored.Value))
	if err != nil || len(decoded) != 2 || decoded["GRAFANA_URL"] != "https://grafana.test" {
		t.Errorf("stored payload keys = %v (err %v), want the merged payload", decoded.Names(), err)
	}
}

// assertSecretsAddAudit checks the single audit record of a secrets add run.
func assertSecretsAddAudit(t *testing.T, auditPath, store, entry string, wantKeys, wantActions []string) {
	t.Helper()
	records := readAuditRecords(t, auditPath)
	if len(records) != 1 {
		t.Fatalf("audit records = %d, want 1", len(records))
	}
	record := records[0]
	if record.Command != "secrets add" || record.Env != "dev" || record.Store != store || record.Entry != entry {
		t.Errorf("audit record = %+v, want secrets add on %s %s", record, store, entry)
	}
	if !slices.Equal(record.Keys, wantKeys) || !slices.Equal(record.Actions, wantActions) {
		t.Errorf("audit keys/actions = %v/%v, want %v/%v", record.Keys, record.Actions, wantKeys, wantActions)
	}
}

func TestSecretsAddMergeWritesOneSecureStringAndAuditsIt(t *testing.T) {
	root, configPath, auditPath := secretsRepo(t, secretsSSMBlock)
	fake := &fakes.FakeSSM{}
	fake.SeedParameter(awsapi.Parameter{
		Name:  ssmEntryDev,
		Value: `{"GRAFANA_URL":"https://grafana.test"}`,
		Type:  awsapi.ParameterTypeSecureString,
	})
	withFakeSecretClients(t, fakeSecretClients{ssm: fake})
	payloadPath := writePayloadFile(t, `{"SENTRY_DSN":"`+cliSentinel+`"}`)

	code, stdout, stderr := runCLI(t, "secrets", "add", "--env", "dev", "--config", configPath,
		"--repo", root, "--from-file", payloadPath)

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if want := "store=ssm entry=/linia/tf/dev env=dev\nadded SENTRY_DSN\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	assertSSMMergedStored(t, fake)
	assertSecretsAddAudit(t, auditPath, "ssm", ssmEntryDev, []string{"GRAFANA_URL", "SENTRY_DSN"}, []string{"added SENTRY_DSN"})
	assertNoSentinel(t, "stdout", stdout)
	assertNoSentinel(t, "stderr", stderr)
	assertNoSentinel(t, "audit log", readFileText(t, auditPath))
}

func TestSecretsAddJSONDocument(t *testing.T) {
	root, configPath, _ := secretsRepo(t, secretsSSMBlock)
	fake := &fakes.FakeSSM{}
	withFakeSecretClients(t, fakeSecretClients{ssm: fake})
	payloadPath := writePayloadFile(t, `{"SENTRY_DSN":"`+cliSentinel+`"}`)

	code, stdout, stderr := runCLI(t, "secrets", "add", "--env", "dev", "--config", configPath,
		"--repo", root, "--from-file", payloadPath, "--json")

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	want := `{"schema_version":1,"env":"dev","store":"ssm","entry":"/linia/tf/dev","dry_run":false,"actions":[{"key":"SENTRY_DSN","action":"added"}],"written":["SENTRY_DSN"],"verified":true}` + "\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	assertNoSentinel(t, "stdout", stdout)
}

func TestSecretsAddReplaceIssuesNoReadCall(t *testing.T) {
	root, configPath, _ := secretsRepo(t, secretsSMBlock)
	fake := &fakes.FakeSecretsManager{}
	fake.SeedSecret(smEntryDev, `{"GRAFANA_URL":"https://grafana.test"}`)
	withFakeSecretClients(t, fakeSecretClients{sm: fake})
	payloadPath := writePayloadFile(t, `{"SENTRY_DSN":"`+cliSentinel+`"}`)

	code, stdout, stderr := runCLI(t, "secrets", "add", "--env", "dev", "--config", configPath,
		"--repo", root, "--from-file", payloadPath, "--replace", "--json")

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	want := `{"schema_version":1,"env":"dev","store":"sm","entry":"linia/tf/dev","dry_run":false,"actions":[],"written":["SENTRY_DSN"],"verified":false}` + "\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	for _, call := range fake.ReadCalls() {
		if strings.HasPrefix(call, "GetSecretValue ") {
			t.Errorf("replace issued %q, want no value read", call)
		}
	}
}

func TestSecretsAddMergeWithoutReadPermissionExitsTwo(t *testing.T) {
	root, configPath, auditPath := secretsRepo(t, secretsSSMBlock)
	fake := &fakes.FakeSSM{}
	fake.SeedParameter(awsapi.Parameter{Name: ssmEntryDev, Value: `{"GRAFANA_URL":"https://grafana.test"}`, Type: awsapi.ParameterTypeSecureString})
	fake.SetError("GetParameter", awsapi.ErrAccessDenied)
	withFakeSecretClients(t, fakeSecretClients{ssm: fake})
	payloadPath := writePayloadFile(t, `{"SENTRY_DSN":"`+cliSentinel+`"}`)
	wantMessage := "tofuops: cannot read the current payload for ssm: dev; re-run with --replace and the full payload to rotate without read permission\n"

	code, _, stderr := runCLI(t, "secrets", "add", "--env", "dev", "--config", configPath,
		"--repo", root, "--from-file", payloadPath)

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d", code, exitcode.Usage)
	}
	if stderr != wantMessage {
		t.Errorf("stderr = %q, want %q", stderr, wantMessage)
	}
	if calls := fake.MutatingCalls(); len(calls) != 0 {
		t.Errorf("a refused merge wrote %v, want nothing", calls)
	}
	records := readAuditRecords(t, auditPath)
	if len(records) != 1 || records[0].Result != "error" || records[0].ExitCode != exitcode.Usage {
		t.Errorf("audit records = %+v, want one failed record", records)
	}

	fake.Reset()
	code, _, stderr = runCLI(t, "secrets", "add", "--env", "dev", "--config", configPath,
		"--repo", root, "--from-file", payloadPath, "--replace")
	if code != exitcode.OK {
		t.Errorf("replace exit = %d, want 0 (stderr: %s)", code, stderr)
	}
}

func TestSecretsAddRejectsUnknownKeysUnlessAllowed(t *testing.T) {
	root, configPath, _ := secretsRepo(t, secretsSSMBlock)
	fake := &fakes.FakeSSM{}
	withFakeSecretClients(t, fakeSecretClients{ssm: fake})
	payloadPath := writePayloadFile(t, `{"NOT_A_VARIABLE":"`+cliSentinel+`"}`)

	code, _, stderr := runCLI(t, "secrets", "add", "--env", "dev", "--config", configPath,
		"--repo", root, "--from-file", payloadPath)

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d", code, exitcode.Usage)
	}
	if !strings.Contains(stderr, "NOT_A_VARIABLE") {
		t.Errorf("stderr = %q, want it to name NOT_A_VARIABLE", stderr)
	}
	if calls := fake.MutatingCalls(); len(calls) != 0 {
		t.Errorf("an unknown key wrote %v, want nothing", calls)
	}

	code, _, stderr = runCLI(t, "secrets", "add", "--env", "dev", "--config", configPath,
		"--repo", root, "--from-file", payloadPath, "--allow-unknown")
	if code != exitcode.OK {
		t.Errorf("exit with --allow-unknown = %d, want 0 (stderr: %s)", code, stderr)
	}
}

func TestSecretsAddFlagValidation(t *testing.T) {
	root, configPath, _ := secretsRepo(t, secretsSSMBlock)
	withFakeSecretClients(t, fakeSecretClients{ssm: &fakes.FakeSSM{}})
	payloadPath := writePayloadFile(t, `{"SENTRY_DSN":"value-one"}`)
	base := []string{"secrets", "add", "--config", configPath, "--repo", root}

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"missing env", append(slices.Clone(base), "--from-file", payloadPath), "requires --env"},
		{"both inputs", append(slices.Clone(base), "--env", "dev", "--from-file", payloadPath, "--stdin"), "exactly one of --from-file and --stdin"},
		{"no input", append(slices.Clone(base), "--env", "dev"), "exactly one of --from-file and --stdin"},
		{"merge and replace", append(slices.Clone(base), "--env", "dev", "--from-file", payloadPath, "--merge", "--replace"), "--merge and --replace are mutually exclusive"},
		{"unknown environment", append(slices.Clone(base), "--env", "staging", "--from-file", payloadPath), "is not configured"},
	}
	for _, tc := range cases {
		code, stdout, stderr := runCLI(t, tc.args...)
		if code != exitcode.Usage {
			t.Errorf("%s: exit = %d, want %d", tc.name, code, exitcode.Usage)
		}
		if !strings.Contains(stderr, tc.want) {
			t.Errorf("%s: stderr = %q, want it to contain %q", tc.name, stderr, tc.want)
		}
		if stdout != "" {
			t.Errorf("%s: stdout = %q, want empty", tc.name, stdout)
		}
	}
}

func TestSecretsAddRejectsAnInvalidPayload(t *testing.T) {
	root, configPath, _ := secretsRepo(t, secretsSSMBlock)
	fake := &fakes.FakeSSM{}
	withFakeSecretClients(t, fakeSecretClients{ssm: fake})
	payloadPath := writePayloadFile(t, `{"SENTRY_DSN":"line one\nline two"}`)

	code, _, stderr := runCLI(t, "secrets", "add", "--env", "dev", "--config", configPath,
		"--repo", root, "--from-file", payloadPath)

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d", code, exitcode.Usage)
	}
	want := "value for SENTRY_DSN contains a newline, which is not supported by the TF_VAR export container"
	if !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want it to contain %q", stderr, want)
	}
	if calls := fake.MutatingCalls(); len(calls) != 0 {
		t.Errorf("an invalid payload wrote %v, want nothing", calls)
	}
}

func TestSecretsAddWithoutAStoreExitsTwo(t *testing.T) {
	root, configPath, _ := secretsRepo(t, "")
	payloadPath := writePayloadFile(t, `{"SENTRY_DSN":"value-one"}`)

	code, _, stderr := runCLI(t, "secrets", "add", "--env", "dev", "--config", configPath,
		"--repo", root, "--from-file", payloadPath)

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d", code, exitcode.Usage)
	}
	if !strings.Contains(stderr, configPath) || !strings.Contains(stderr, "secrets.kind") {
		t.Errorf("stderr = %q, want it to name %s and secrets.kind", stderr, configPath)
	}
}

func TestSecretsAddFailsWhenTheRepositoryCannotBeRead(t *testing.T) {
	root, configPath, _ := secretsRepo(t, secretsSSMBlock)
	if err := os.RemoveAll(filepath.Join(root, "tf")); err != nil {
		t.Fatalf("remove tf: %v", err)
	}
	payloadPath := writePayloadFile(t, `{"SENTRY_DSN":"value-one"}`)

	code, _, stderr := runCLI(t, "secrets", "add", "--env", "dev", "--config", configPath,
		"--repo", root, "--from-file", payloadPath)

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d", code, exitcode.Usage)
	}
	if stderr == "" {
		t.Error("stderr is empty, want the repository parse error")
	}
}

func TestSecretsAddReadsThePayloadFromStdin(t *testing.T) {
	root, configPath, _ := secretsRepo(t, secretsSSMBlock)
	fake := &fakes.FakeSSM{}
	withFakeSecretClients(t, fakeSecretClients{ssm: fake})
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	if _, err := writer.WriteString(`{"SENTRY_DSN":"value-one"}`); err != nil {
		t.Fatalf("write stdin: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close stdin: %v", err)
	}
	previous := os.Stdin
	os.Stdin = reader
	t.Cleanup(func() {
		os.Stdin = previous
		_ = reader.Close()
	})

	code, stdout, stderr := runCLI(t, "secrets", "add", "--env", "dev", "--config", configPath,
		"--repo", root, "--stdin")

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stdout, "added SENTRY_DSN") {
		t.Errorf("stdout = %q, want the added action", stdout)
	}
}
