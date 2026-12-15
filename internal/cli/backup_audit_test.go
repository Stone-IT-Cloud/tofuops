package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/audit"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

const cliFixtureBackupLayout = "20060102T150405.000000000Z"

func cliBackupRetentionWorkspace(t *testing.T, backupsBlock string) (configPath string) {
	t.Helper()
	root := t.TempDir()
	document := `schema_version: 1
project: linia
account_id: "` + setupAccount + `"
region: ` + setupRegion + `
state:
  prefix: tofuops
envs: [dev]
github:
  org: Stone-IT-Cloud
  repo: linia
` + backupsBlock
	configPath = filepath.Join(root, "tofuops.yaml")
	mustWrite(t, configPath, document)
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	t.Setenv(audit.EnvAuditLog, auditPath)
	return configPath
}

func seedOldCLIBackups(t *testing.T, backupRoot string, count int) []string {
	t.Helper()
	envDir := filepath.Join(backupRoot, "dev")
	if err := os.MkdirAll(envDir, 0o700); err != nil {
		t.Fatalf("create env backup dir: %v", err)
	}
	now := time.Now().UTC().Add(-time.Hour)
	bases := make([]string, 0, count)
	for i := 0; i < count; i++ {
		base := now.Add(-time.Duration(i)*time.Minute).Format(cliFixtureBackupLayout) + "-old" + string(rune('a'+i))
		for _, suffix := range []string{".tfstate", ".json"} {
			if err := os.WriteFile(filepath.Join(envDir, base+suffix), []byte("{}"), 0o600); err != nil {
				t.Fatalf("write old backup %s: %v", base+suffix, err)
			}
		}
		bases = append(bases, base)
	}
	return bases
}

func assertBackupsPruned(t *testing.T, backupRoot string, bases []string) {
	t.Helper()
	envDir := filepath.Join(backupRoot, "dev")
	for _, base := range bases {
		if _, err := os.Stat(filepath.Join(envDir, base+".tfstate")); !os.IsNotExist(err) {
			t.Errorf("old backup %s was not pruned (stat error %v)", base, err)
		}
		if _, err := os.Stat(filepath.Join(envDir, base+".json")); !os.IsNotExist(err) {
			t.Errorf("old manifest %s was not pruned (stat error %v)", base, err)
		}
	}
}

func TestStateBackupTextReportsPrunedCount(t *testing.T) {
	configPath := cliBackupRetentionWorkspace(t, "backups:\n  keep_last: 1\n  max_age_days: 0\n")
	backupRoot := cliBackupDir(t)
	oldBases := seedOldCLIBackups(t, backupRoot, 2)
	bucket := cliSeededBucket()
	meta := bucket.SeedObject(setupBucket, cliStateKey, []byte(`{"version":4,"serial":1}`))
	withFakeBucketAPI(t, bucket)

	code, stdout, stderr := runCLI(t, "state", "backup", "--config", configPath, "--env", "dev")
	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("stdout lines = %q, want the backup line and the pruned line", stdout)
	}
	if !strings.Contains(lines[0], " version="+meta.VersionID+" ") {
		t.Errorf("first line = %q, want the backup report", lines[0])
	}
	if lines[1] != "pruned 2 backups" {
		t.Errorf("second line = %q, want pruned 2 backups", lines[1])
	}
	assertBackupsPruned(t, backupRoot, oldBases)
}

func TestStateBackupJSONReportsPrunedCount(t *testing.T) {
	configPath := cliBackupRetentionWorkspace(t, "backups:\n  keep_last: 1\n  max_age_days: 0\n")
	backupRoot := cliBackupDir(t)
	oldBases := seedOldCLIBackups(t, backupRoot, 2)
	bucket := cliSeededBucket()
	bucket.SeedObject(setupBucket, cliStateKey, []byte(`{"version":4,"serial":1}`))
	withFakeBucketAPI(t, bucket)

	code, stdout, stderr := runCLI(t, "state", "backup", "--config", configPath, "--env", "dev", "--json")
	if code != exitcode.OK {
		t.Fatalf("json exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if stderr != "" {
		t.Errorf("json stderr = %q, want empty", stderr)
	}
	doc := readJSONDocument(t, stdout)
	if len(doc) != 9 {
		t.Errorf("json document keys = %v, want the 9 backup fields", doc)
	}
	if doc["pruned"] != float64(2) {
		t.Errorf("pruned = %v, want 2", doc["pruned"])
	}
	assertBackupsPruned(t, backupRoot, oldBases)
}

func TestAuditStreamWithJSONKeepsStdoutOneDocument(t *testing.T) {
	configPath, _ := setupWorkspace(t, "")
	t.Setenv(audit.EnvAuditLog, audit.StreamPath)
	seedStateListBucket(t)

	code, stdout, stderr := runCLI(t, "state", "list", "--config", configPath, "--env", "dev", "--json")
	if code != exitcode.OK {
		t.Fatalf("json exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	doc := readJSONDocument(t, stdout)
	if doc["env"] != "dev" {
		t.Errorf("json document env = %v, want dev", doc["env"])
	}
	lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
	if len(lines) != 1 || lines[0] == "" {
		t.Fatalf("stderr = %q, want one JSONL audit line", stderr)
	}
	var record audit.Record
	if err := json.Unmarshal([]byte(lines[0]), &record); err != nil {
		t.Fatalf("stderr audit line is not JSON: %v (%q)", err, lines[0])
	}
	if record.Command != "state list" || record.Env != "dev" || record.Result != "ok" || record.ExitCode != exitcode.OK {
		t.Errorf("audit record = %+v, want the state list record on dev", record)
	}
}

func TestAuditStreamWithoutJSONWritesToStdout(t *testing.T) {
	configPath, _ := setupWorkspace(t, "")
	t.Setenv(audit.EnvAuditLog, audit.StreamPath)
	seedStateListBucket(t)

	code, stdout, stderr := runCLI(t, "state", "list", "--config", configPath, "--env", "dev")
	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if len(lines) < 2 {
		t.Fatalf("stdout = %q, want the text report and the audit line", stdout)
	}
	if lines[0] != "VERSION_ID  LAST_MODIFIED  SIZE  LATEST" {
		t.Errorf("first line = %q, want the text table header", lines[0])
	}
	var record audit.Record
	last := lines[len(lines)-1]
	if err := json.Unmarshal([]byte(last), &record); err != nil {
		t.Fatalf("last stdout line is not a JSONL audit record: %v (%q)", err, last)
	}
	if record.Command != "state list" || record.Env != "dev" || record.Result != "ok" {
		t.Errorf("audit record = %+v, want the state list record on dev", record)
	}
}
