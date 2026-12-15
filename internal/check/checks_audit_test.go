package check

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/audit"
)

func TestAUD001AuditLogWritable(t *testing.T) {
	withWritableAudit(t)
	fixture := newConvergedFixture(t)
	assertCheckPass(t, "AUD-001", &fixture.env)
}

func TestAUD001AuditLogNotWritable(t *testing.T) {
	fixture := newConvergedFixture(t)
	parent := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(parent, []byte("x"), 0o600); err != nil {
		t.Fatalf("write parent file: %v", err)
	}
	t.Setenv(audit.EnvAuditLog, filepath.Join(parent, "audit.jsonl"))

	assertCheckFail(t, "AUD-001", &fixture.env, SeverityFail)
}
