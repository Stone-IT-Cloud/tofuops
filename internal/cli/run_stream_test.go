package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/audit"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

func newStreamRunFixture(t *testing.T) *runFixture {
	t.Helper()
	fixture := newRunFixture(t)
	t.Setenv(audit.EnvAuditLog, audit.StreamPath)
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))
	return fixture
}

func planSidecarPath(planPath string) string {
	return planPath + ".sha256.json"
}

func readPlanSidecar(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // test reads the sidecar it just wrote.
	if err != nil {
		t.Fatalf("read sidecar %s: %v", path, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode sidecar %s: %v (%q)", path, err, data)
	}
	return doc
}

func assertSidecarDigest(t *testing.T, planPath, hash string) {
	t.Helper()
	sidecarPath := planSidecarPath(planPath)
	info, err := os.Stat(sidecarPath)
	if err != nil {
		t.Fatalf("sidecar %s: %v", sidecarPath, err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("sidecar %s mode = %#o, want 0600", sidecarPath, perm)
	}
	doc := readPlanSidecar(t, sidecarPath)
	if len(doc) != 2 || doc["env"] != "dev" || doc["plan_sha256"] != hash {
		t.Errorf("sidecar = %v, want env dev and plan_sha256 %s", doc, hash)
	}
}

func TestRunPlanWithAuditStreamWritesSidecarDigest(t *testing.T) {
	fixture := newStreamRunFixture(t)

	code, doc, stderr := fixture.planIn(t)
	if code != exitcode.OK || doc == nil {
		t.Fatalf("plan exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	planFile, _ := doc["plan_file"].(string)
	planPath := filepath.Join(fixture.root, planFile)
	hash := sha256File(t, planPath)
	if doc["plan_sha256"] != hash {
		t.Errorf("plan_sha256 = %v, want %s", doc["plan_sha256"], hash)
	}
	assertSidecarDigest(t, planPath, hash)
}

func TestRunPlanWithAuditStreamWritesSidecarForADestructivePlan(t *testing.T) {
	fixture := newStreamRunFixture(t)
	fixture.exec.showJSON = runDestroyShowJSON

	code, doc, stderr := fixture.planIn(t)
	if code != exitcode.Drift || doc == nil {
		t.Fatalf("plan exit = %d, want 3 (stderr: %s)", code, stderr)
	}
	planFile, _ := doc["plan_file"].(string)
	planPath := filepath.Join(fixture.root, planFile)
	assertSidecarDigest(t, planPath, sha256File(t, planPath))
}

func TestRunApplyWithAuditStreamVerifiesSidecarAndApplies(t *testing.T) {
	fixture := newStreamRunFixture(t)
	code, planDoc, stderr := fixture.planIn(t)
	if code != exitcode.OK || planDoc == nil {
		t.Fatalf("plan exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	planFile, _ := planDoc["plan_file"].(string)
	planPath := filepath.Join(fixture.root, planFile)
	hash := sha256File(t, planPath)

	code, stdout, stderr := runCLI(t, "run", "apply", "--repo", ".", "--plan", planFile, "--json")

	if code != exitcode.OK {
		t.Fatalf("apply exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	doc := readJSONDocument(t, stdout)
	if doc["env"] != "dev" || doc["applied"] != true || doc["plan_sha256"] != hash {
		t.Errorf("apply document = %v, want env dev, applied true and plan_sha256 %s", doc, hash)
	}
	if got := fixture.exec.runCalls("apply"); len(got) != 1 {
		t.Errorf("apply calls = %v, want one", got)
	}
	if _, err := os.Stat(planPath); !os.IsNotExist(err) {
		t.Errorf("plan file still exists after a successful apply: %v", err)
	}
}

type sidecarCase struct {
	name   string
	mutate func(t *testing.T, planPath, sidecarPath, hash string)
	want   string
}

func TestRunApplyWithAuditStreamRejectsAMismatchedOrMissingSidecar(t *testing.T) {
	cases := []sidecarCase{
		{"missing sidecar", func(t *testing.T, _, sidecarPath, _ string) {
			if err := os.Remove(sidecarPath); err != nil {
				t.Fatalf("remove sidecar: %v", err)
			}
		}, "no digest sidecar"},
		{"wrong env", func(t *testing.T, _, sidecarPath, hash string) {
			writePlanSidecar(t, sidecarPath, `{"env":"prod","plan_sha256":"`+hash+`"}`)
		}, `"prod"`},
		{"wrong hash", func(t *testing.T, _, sidecarPath, _ string) {
			writePlanSidecar(t, sidecarPath, `{"env":"dev","plan_sha256":"`+strings.Repeat("0", 64)+`"}`)
		}, "does not match the digest sidecar"},
		{"unparsable sidecar", func(t *testing.T, _, sidecarPath, _ string) {
			writePlanSidecar(t, sidecarPath, `{"env":`)
		}, "not valid JSON"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runBadSidecarCase(t, tc)
		})
	}
}

func runBadSidecarCase(t *testing.T, tc sidecarCase) {
	t.Helper()
	fixture := newStreamRunFixture(t)
	code, planDoc, stderr := fixture.planIn(t)
	if code != exitcode.OK || planDoc == nil {
		t.Fatalf("plan exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	planFile, _ := planDoc["plan_file"].(string)
	planPath := filepath.Join(fixture.root, planFile)
	hash := sha256File(t, planPath)
	tc.mutate(t, planPath, planSidecarPath(planPath), hash)

	code, stdout, stderr := runCLI(t, "run", "apply", "--repo", ".", "--plan", planFile, "--json")

	if code != exitcode.Usage {
		t.Fatalf("apply exit = %d, want 2 (stderr: %s)", code, stderr)
	}
	doc := readJSONDocument(t, stdout)
	message, _ := doc["error"].(string)
	for _, want := range []string{tc.want, `re-run "tofuops run plan"`} {
		if !strings.Contains(message, want) {
			t.Errorf("error = %q, want it to contain %q", message, want)
		}
	}
	if !strings.Contains(stderr, `re-run "tofuops run plan"`) {
		t.Errorf("stderr = %q, want the re-run message", stderr)
	}
	if got := fixture.exec.runCalls("apply"); len(got) != 0 {
		t.Errorf("apply calls = %v, want none", got)
	}
	assertNoBackup(t, fixture.backupRoot)
}

func TestRunPlanWithFileAuditLogWritesNoSidecarAndAppliesByRecord(t *testing.T) {
	fixture := newRunFixture(t)
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))
	code, planDoc, stderr := fixture.planIn(t)
	if code != exitcode.OK || planDoc == nil {
		t.Fatalf("plan exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	planFile, _ := planDoc["plan_file"].(string)
	planPath := filepath.Join(fixture.root, planFile)
	hash := sha256File(t, planPath)
	if _, err := os.Stat(planSidecarPath(planPath)); !os.IsNotExist(err) {
		t.Fatalf("file audit plan wrote a sidecar (stat error %v), want none", err)
	}

	code, stdout, stderr := runCLI(t, "run", "apply", "--repo", ".", "--plan", planFile, "--json")

	if code != exitcode.OK {
		t.Fatalf("apply exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	doc := readJSONDocument(t, stdout)
	if doc["applied"] != true || doc["plan_sha256"] != hash {
		t.Errorf("apply document = %v, want applied true and plan_sha256 %s", doc, hash)
	}
	if records := readAuditRecords(t, fixture.auditPath); len(records) != 2 {
		t.Errorf("audit records = %d, want the plan and apply records", len(records))
	}
}

func writePlanSidecar(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write sidecar %s: %v", path, err)
	}
}
