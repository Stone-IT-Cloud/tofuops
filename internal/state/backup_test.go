package state_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/state"
)

const (
	testBucket  = "linia-tfstate-454334563305"
	testKey     = "tofuops/dev/terraform.tfstate"
	testProject = "linia"
)

func seededBucket(t *testing.T) *fakes.FakeBucket {
	t.Helper()
	bucket := &fakes.FakeBucket{}
	bucket.SeedBucket(testBucket, "us-east-1")
	bucket.SeedVersioning(testBucket, awsapi.VersioningEnabled)
	return bucket
}

func sha256Hex(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func readManifestFile(t *testing.T, path string) state.Manifest {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // test reads its own fixture.
	if err != nil {
		t.Fatalf("read manifest %s: %v", path, err)
	}
	var manifest state.Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatalf("decode manifest %s: %v", path, err)
	}
	return manifest
}

func TestBackupStateWritesStateManifestAndLatestPointer(t *testing.T) {
	backupRoot := t.TempDir()
	t.Setenv(state.EnvBackupDir, backupRoot)
	bucket := seededBucket(t)
	body := []byte(`{"version":4,"serial":1}`)
	meta := bucket.SeedObject(testBucket, testKey, body)

	manifest, pruned, err := state.BackupState(context.Background(), bucket, testBucket, testKey, "dev", testProject, state.DefaultRetention())
	if err != nil {
		t.Fatalf("BackupState: %v", err)
	}
	if pruned != 0 {
		t.Errorf("pruned = %d, want 0 on an empty backup directory", pruned)
	}
	assertBackupManifest(t, manifest, meta, body)
	assertBackupFiles(t, manifest, body)
	assertLatestPointer(t, backupRoot, manifest, meta)
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("backup issued mutating calls %v, want none", calls)
	}
}

func assertBackupManifest(t *testing.T, manifest state.Manifest, meta awsapi.ObjectMeta, body []byte) {
	t.Helper()
	if manifest.Bucket != testBucket || manifest.Key != testKey || manifest.VersionID != meta.VersionID {
		t.Errorf("manifest identity = %+v, want bucket/key/version %s/%s/%s", manifest, testBucket, testKey, meta.VersionID)
	}
	if manifest.Size != int64(len(body)) || manifest.SHA256 != sha256Hex(body) {
		t.Errorf("manifest size/sha = %d/%s, want %d/%s", manifest.Size, manifest.SHA256, len(body), sha256Hex(body))
	}
	if manifest.Path == "" || !strings.HasSuffix(manifest.Path, ".tfstate") {
		t.Fatalf("manifest path = %q, want a .tfstate path", manifest.Path)
	}
}

func assertBackupFiles(t *testing.T, manifest state.Manifest, body []byte) {
	t.Helper()
	stored, err := os.ReadFile(manifest.Path) //nolint:gosec // test reads its own backup.
	if err != nil {
		t.Fatalf("read state backup: %v", err)
	}
	if string(stored) != string(body) {
		t.Errorf("backup body = %q, want %q", stored, body)
	}
	assertPrivateFile(t, manifest.Path)
	manifestJSONPath := strings.TrimSuffix(manifest.Path, ".tfstate") + ".json"
	written := readManifestFile(t, manifestJSONPath)
	if written.SHA256 != manifest.SHA256 || written.VersionID != manifest.VersionID || written.Size != manifest.Size {
		t.Errorf("manifest JSON = %+v, want hash/version/size matching %+v", written, manifest)
	}
	assertPrivateFile(t, manifestJSONPath)
}

func assertLatestPointer(t *testing.T, backupRoot string, manifest state.Manifest, meta awsapi.ObjectMeta) {
	t.Helper()
	envDir := filepath.Join(backupRoot, "dev")
	assertPrivateDir(t, envDir)
	latest := readManifestFile(t, filepath.Join(envDir, "latest.json"))
	if latest.VersionID != meta.VersionID || latest.SHA256 != manifest.SHA256 {
		t.Errorf("latest.json = %+v, want it to point at %+v", latest, manifest)
	}
	assertPrivateFile(t, filepath.Join(envDir, "latest.json"))
	loaded, err := state.LatestBackup("dev", testProject)
	if err != nil {
		t.Fatalf("LatestBackup: %v", err)
	}
	if loaded.VersionID != meta.VersionID || loaded.SHA256 != manifest.SHA256 {
		t.Errorf("LatestBackup = %+v, want the latest manifest", loaded)
	}
}

func TestBackupStateDefaultsToTheProjectBackupDirectory(t *testing.T) {
	t.Setenv(state.EnvBackupDir, "")
	t.Chdir(t.TempDir())
	bucket := seededBucket(t)
	bucket.SeedObject(testBucket, testKey, []byte("state"))

	manifest, _, err := state.BackupState(context.Background(), bucket, testBucket, testKey, "dev", testProject, state.DefaultRetention())
	if err != nil {
		t.Fatalf("BackupState: %v", err)
	}
	wantDir := filepath.Join(".tofuops", "backups", testProject, "dev")
	if filepath.Dir(manifest.Path) != wantDir {
		t.Errorf("backup directory = %q, want %q", filepath.Dir(manifest.Path), wantDir)
	}
}

func TestBackupStateEmptyBodyFailsWithoutWritingFiles(t *testing.T) {
	backupRoot := t.TempDir()
	t.Setenv(state.EnvBackupDir, backupRoot)
	bucket := seededBucket(t)
	bucket.SeedObject(testBucket, testKey, []byte{})

	_, _, err := state.BackupState(context.Background(), bucket, testBucket, testKey, "dev", testProject, state.DefaultRetention())

	requireExitCode(t, err, exitcode.AWS)
	if err.Error() != "state object "+testKey+" is empty" {
		t.Errorf("error = %q, want the empty-state message", err)
	}
	if _, statErr := os.Stat(filepath.Join(backupRoot, "dev")); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("backup directory was written (stat error %v), want no file", statErr)
	}
}

func TestBackupStateReadFailureFailsClosed(t *testing.T) {
	backupRoot := t.TempDir()
	t.Setenv(state.EnvBackupDir, backupRoot)
	bucket := seededBucket(t)
	bucket.SetError("GetObject", awsapi.ErrAccessDenied)

	_, _, err := state.BackupState(context.Background(), bucket, testBucket, testKey, "dev", testProject, state.DefaultRetention())

	requireExitCode(t, err, exitcode.AWS)
	if _, statErr := os.Stat(filepath.Join(backupRoot, "dev")); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("backup directory was written (stat error %v), want no file", statErr)
	}
}

func TestBackupStateUnwritableDirectoryFails(t *testing.T) {
	file := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	t.Setenv(state.EnvBackupDir, file)
	bucket := seededBucket(t)
	bucket.SeedObject(testBucket, testKey, []byte("state"))

	_, _, err := state.BackupState(context.Background(), bucket, testBucket, testKey, "dev", testProject, state.DefaultRetention())

	requireExitCode(t, err, exitcode.AWS)
}

func TestBackupStateUpdatesLatestPointerOnEachRun(t *testing.T) {
	backupRoot := t.TempDir()
	t.Setenv(state.EnvBackupDir, backupRoot)
	bucket := seededBucket(t)
	firstMeta := bucket.SeedObject(testBucket, testKey, []byte("first"))
	first, _, err := state.BackupState(context.Background(), bucket, testBucket, testKey, "dev", testProject, state.DefaultRetention())
	if err != nil {
		t.Fatalf("first BackupState: %v", err)
	}
	secondMeta := bucket.SeedObject(testBucket, testKey, []byte("second"))
	if secondMeta.VersionID == firstMeta.VersionID {
		t.Fatal("the fake produced the same version twice")
	}

	second, _, err := state.BackupState(context.Background(), bucket, testBucket, testKey, "dev", testProject, state.DefaultRetention())
	if err != nil {
		t.Fatalf("second BackupState: %v", err)
	}
	latest := readManifestFile(t, filepath.Join(backupRoot, "dev", "latest.json"))
	if latest.VersionID != secondMeta.VersionID || latest.SHA256 != second.SHA256 {
		t.Errorf("latest.json = %+v, want %+v", latest, second)
	}
	if _, err := os.Stat(first.Path); err != nil {
		t.Errorf("first backup file missing: %v", err)
	}
}

func TestBackupAllVersionsDownloadsObjectsAndRecordsDeleteMarkers(t *testing.T) {
	bucket := seededBucket(t)
	seedBackupAllVersions(t, bucket)
	outDir := filepath.Join(t.TempDir(), "backup")

	manifests, err := state.BackupAllVersions(context.Background(), bucket, testBucket, "tofuops/dev/", outDir)
	if err != nil {
		t.Fatalf("BackupAllVersions: %v", err)
	}
	if len(manifests) != 3 {
		t.Fatalf("manifests = %d, want 3", len(manifests))
	}
	assertVersionManifests(t, manifests)
	assertBackupIndex(t, outDir)
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("BackupAllVersions issued mutating calls %v, want none", calls)
	}
}

func seedBackupAllVersions(t *testing.T, bucket *fakes.FakeBucket) {
	t.Helper()
	now := time.Now().UTC().Add(-time.Hour)
	bucket.SeedObjectVersion(testBucket, "tofuops/dev/a.tfstate", awsapi.ObjectVersion{VersionID: "v1", LastModified: now}, []byte("one"))
	bucket.SeedObjectVersion(testBucket, "tofuops/dev/a.tfstate", awsapi.ObjectVersion{VersionID: "v2", LastModified: now.Add(time.Minute)}, []byte("two"))
	bucket.SeedObjectVersion(testBucket, "tofuops/dev/a.tfstate", awsapi.ObjectVersion{VersionID: "v3", LastModified: now.Add(2 * time.Minute), DeleteMarker: true}, nil)
}

func assertVersionManifests(t *testing.T, manifests []state.Manifest) {
	t.Helper()
	markers := 0
	downloaded := 0
	for _, manifest := range manifests {
		if manifest.DeleteMarker {
			markers++
			if manifest.SHA256 != "" {
				t.Errorf("delete marker manifest has a hash: %+v", manifest)
			}
			continue
		}
		downloaded++
		data, readErr := os.ReadFile(manifest.Path) //nolint:gosec // test reads its own backup.
		if readErr != nil {
			t.Fatalf("read %s: %v", manifest.Path, readErr)
		}
		if manifest.SHA256 != sha256Hex(data) {
			t.Errorf("manifest %s sha = %s, want hash of its file", manifest.VersionID, manifest.SHA256)
		}
	}
	if downloaded != 2 || markers != 1 {
		t.Errorf("downloaded/markers = %d/%d, want 2/1", downloaded, markers)
	}
}

func assertBackupIndex(t *testing.T, outDir string) {
	t.Helper()
	indexData, err := os.ReadFile(filepath.Join(outDir, "index.json")) //nolint:gosec // test reads its own index.
	if err != nil {
		t.Fatalf("read index.json: %v", err)
	}
	var index map[string]any
	if err := json.Unmarshal(indexData, &index); err != nil {
		t.Fatalf("decode index.json: %v", err)
	}
	if index["total"] != float64(3) || index["versions"] != float64(2) || index["delete_markers"] != float64(1) {
		t.Errorf("index = %v, want total=3 versions=2 delete_markers=1", index)
	}
}

func assertPrivateFile(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("file %s mode = %#o, want 0600", path, perm)
	}
}

func assertPrivateDir(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Errorf("directory %s mode = %#o, want 0700", path, perm)
	}
}
