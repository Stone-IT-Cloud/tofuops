package state_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/state"
)

const fixtureBackupLayout = "20060102T150405.000000000Z"

func fixtureBackupBase(ts time.Time, label string) string {
	return ts.UTC().Format(fixtureBackupLayout) + "-" + label
}

func writeFixtureBackupPair(t *testing.T, dir, base string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("create fixture dir %s: %v", dir, err)
	}
	for _, suffix := range []string{".tfstate", ".json"} {
		path := filepath.Join(dir, base+suffix)
		if err := os.WriteFile(path, []byte(`{"fixture":true}`), 0o600); err != nil {
			t.Fatalf("write fixture %s: %v", path, err)
		}
	}
}

func requireFileExists(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Errorf("expected %s to exist: %v", path, err)
	}
}

func requireFileAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("expected %s to be absent, stat error = %v", path, err)
	}
}

func TestPruneBackupsKeepsTheNewestKeepLast(t *testing.T) {
	now := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	dir := t.TempDir()
	bases := make([]string, 0, 5)
	for i := 0; i < 5; i++ {
		base := fixtureBackupBase(now.Add(-time.Duration(i)*time.Minute), fmt.Sprintf("v%d", i+1))
		writeFixtureBackupPair(t, dir, base)
		bases = append(bases, base)
	}

	pruned, err := state.PruneBackups(dir, state.Retention{KeepLast: 2}, now, bases[0])
	if err != nil {
		t.Fatalf("PruneBackups: %v", err)
	}
	if pruned != 3 {
		t.Errorf("pruned = %d, want 3", pruned)
	}
	for i, base := range bases {
		for _, suffix := range []string{".tfstate", ".json"} {
			path := filepath.Join(dir, base+suffix)
			if i < 2 {
				requireFileExists(t, path)
			} else {
				requireFileAbsent(t, path)
			}
		}
	}
}

func TestPruneBackupsMaxAgeBoundaryKeepsOnlyNewerAndTheCurrentFile(t *testing.T) {
	now := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	dir := t.TempDir()
	recent := fixtureBackupBase(now.Add(-9*24*time.Hour), "recent")
	boundary := fixtureBackupBase(now.Add(-10*24*time.Hour), "boundary")
	old := fixtureBackupBase(now.Add(-11*24*time.Hour), "old")
	current := fixtureBackupBase(now.Add(-20*24*time.Hour), "current")
	for _, base := range []string{recent, boundary, old, current} {
		writeFixtureBackupPair(t, dir, base)
	}

	pruned, err := state.PruneBackups(dir, state.Retention{MaxAgeDays: 10}, now, current)
	if err != nil {
		t.Fatalf("PruneBackups: %v", err)
	}
	if pruned != 2 {
		t.Errorf("pruned = %d, want 2 (boundary and old)", pruned)
	}
	for _, base := range []string{recent, current} {
		requireFileExists(t, filepath.Join(dir, base+".tfstate"))
		requireFileExists(t, filepath.Join(dir, base+".json"))
	}
	for _, base := range []string{boundary, old} {
		requireFileAbsent(t, filepath.Join(dir, base+".tfstate"))
		requireFileAbsent(t, filepath.Join(dir, base+".json"))
	}
}

func TestPruneBackupsNeverPrunesTheCurrentFile(t *testing.T) {
	now := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	dir := t.TempDir()
	newest := fixtureBackupBase(now, "newest")
	middle := fixtureBackupBase(now.Add(-time.Hour), "middle")
	current := fixtureBackupBase(now.Add(-30*24*time.Hour), "current")
	for _, base := range []string{newest, middle, current} {
		writeFixtureBackupPair(t, dir, base)
	}

	pruned, err := state.PruneBackups(dir, state.Retention{KeepLast: 1}, now, current)
	if err != nil {
		t.Fatalf("PruneBackups: %v", err)
	}
	if pruned != 1 {
		t.Errorf("pruned = %d, want 1 (middle only)", pruned)
	}
	requireFileExists(t, filepath.Join(dir, newest+".tfstate"))
	requireFileExists(t, filepath.Join(dir, current+".tfstate"))
	requireFileExists(t, filepath.Join(dir, current+".json"))
	requireFileAbsent(t, filepath.Join(dir, middle+".tfstate"))
	requireFileAbsent(t, filepath.Join(dir, middle+".json"))
}

func TestPruneBackupsLeavesLocksLatestTeardownAndStraysUntouched(t *testing.T) {
	now := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	dir := t.TempDir()
	oldPair := fixtureBackupBase(now.Add(-2*time.Hour), "old")
	current := fixtureBackupBase(now, "current")
	writeFixtureBackupPair(t, dir, oldPair)
	writeFixtureBackupPair(t, dir, current)

	locksDir := filepath.Join(dir, "locks")
	requireNoError(t, os.MkdirAll(locksDir, 0o700))
	locksFile := filepath.Join(locksDir, oldPair+".lock.json")
	requireNoError(t, os.WriteFile(locksFile, []byte("{}"), 0o600))
	latestPath := filepath.Join(dir, "latest.json")
	requireNoError(t, os.WriteFile(latestPath, []byte("{}"), 0o600))
	indexPath := filepath.Join(dir, "index.json")
	requireNoError(t, os.WriteFile(indexPath, []byte("{}"), 0o600))
	teardownDir := filepath.Join(dir, "bucket-teardown-20260102T150405.000000000Z")
	requireNoError(t, os.MkdirAll(teardownDir, 0o700))
	teardownFile := filepath.Join(teardownDir, oldPair+".tfstate")
	requireNoError(t, os.WriteFile(teardownFile, []byte("{}"), 0o600))
	stray := filepath.Join(dir, "notes.txt")
	requireNoError(t, os.WriteFile(stray, []byte("keep me"), 0o600))
	manual := fixtureBackupBase(now.Add(-4*time.Hour), "manual")
	requireNoError(t, os.WriteFile(filepath.Join(dir, "manual.tfstate"), []byte("{}"), 0o600))
	requireNoError(t, os.WriteFile(filepath.Join(dir, "manual.json"), []byte("{}"), 0o600))
	orphanState := filepath.Join(dir, manual+".tfstate")
	requireNoError(t, os.WriteFile(orphanState, []byte("{}"), 0o600))
	orphanManifest := filepath.Join(dir, fixtureBackupBase(now.Add(-5*time.Hour), "orphan")+".json")
	requireNoError(t, os.WriteFile(orphanManifest, []byte("{}"), 0o600))

	pruned, err := state.PruneBackups(dir, state.Retention{KeepLast: 1}, now, current)
	if err != nil {
		t.Fatalf("PruneBackups: %v", err)
	}
	if pruned != 1 {
		t.Errorf("pruned = %d, want 1", pruned)
	}
	requireFileAbsent(t, filepath.Join(dir, oldPair+".tfstate"))
	requireFileAbsent(t, filepath.Join(dir, oldPair+".json"))
	for _, path := range []string{
		filepath.Join(dir, current+".tfstate"), filepath.Join(dir, current+".json"),
		locksFile, latestPath, indexPath, teardownFile, stray,
		filepath.Join(dir, "manual.tfstate"), filepath.Join(dir, "manual.json"),
		orphanState, orphanManifest,
	} {
		requireFileExists(t, path)
	}
}

func TestBackupStatePrunesOldBackupsAndReturnsTheCount(t *testing.T) {
	backupRoot := t.TempDir()
	t.Setenv(state.EnvBackupDir, backupRoot)
	envDir := filepath.Join(backupRoot, "dev")
	now := time.Now().UTC()
	for i := 0; i < 2; i++ {
		base := fixtureBackupBase(now.AddDate(0, 0, -(40+i)), fmt.Sprintf("old%d", i))
		writeFixtureBackupPair(t, envDir, base)
	}
	bucket := seededBucket(t)
	bucket.SeedObject(testBucket, testKey, []byte("state-body"))

	manifest, pruned, err := state.BackupState(context.Background(), bucket, testBucket, testKey, "dev", testProject,
		state.Retention{KeepLast: 1, MaxAgeDays: 30})
	if err != nil {
		t.Fatalf("BackupState: %v", err)
	}
	if pruned != 2 {
		t.Errorf("pruned = %d, want 2", pruned)
	}
	requireFileExists(t, manifest.Path)
	entries, err := os.ReadDir(envDir)
	if err != nil {
		t.Fatalf("read env dir: %v", err)
	}
	tfstates := 0
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) == ".tfstate" {
			tfstates++
		}
	}
	if tfstates != 1 {
		t.Errorf(".tfstate files remaining = %d, want only the current backup", tfstates)
	}
}

func requireNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("fixture setup: %v", err)
	}
}
