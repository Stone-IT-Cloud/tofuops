package state_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/state"
)

const teardownIndexFile = "index.json"

func teardownConfig() *config.Config {
	return &config.Config{
		Project:   testProject,
		AccountID: "454334563305",
		Region:    "us-east-1",
		State:     config.State{Bucket: testBucket, Prefix: "tofuops"},
	}
}

// seedTeardownBucket stores 12 live versions across three keys and two delete
// markers, the shape acceptance criterion S1 names.
func seedTeardownBucket(t *testing.T, bucket *fakes.FakeBucket) {
	t.Helper()
	base := time.Now().UTC().Add(-2 * time.Hour)
	keys := []string{
		"tofuops/dev/a/terraform.tfstate",
		"tofuops/dev/b/terraform.tfstate",
		"tofuops/prod/terraform.tfstate",
	}
	for keyIndex, key := range keys {
		for version := 1; version <= 4; version++ {
			body := []byte(fmt.Sprintf("state-%d-%d", keyIndex, version))
			bucket.SeedObjectVersion(testBucket, key, awsapi.ObjectVersion{
				VersionID:    fmt.Sprintf("%s-v%d", filepath.Base(filepath.Dir(key)), version),
				LastModified: base.Add(time.Duration(keyIndex*10+version) * time.Minute),
			}, body)
		}
	}
	bucket.SeedObjectVersion(testBucket, keys[0], awsapi.ObjectVersion{
		VersionID:    "dm-dev",
		LastModified: base.Add(30 * time.Minute),
		DeleteMarker: true,
	}, nil)
	bucket.SeedObjectVersion(testBucket, keys[2], awsapi.ObjectVersion{
		VersionID:    "dm-prod",
		LastModified: base.Add(31 * time.Minute),
		DeleteMarker: true,
	}, nil)
}

// teardownHookBucket lets a test inspect the local backup before the first
// delete call reaches the fake.
type teardownHookBucket struct {
	*fakes.FakeBucket
	beforeDelete func()
}

func (b *teardownHookBucket) DeleteObjects(ctx context.Context, bucket string, versions []awsapi.ObjectVersion) error {
	if b.beforeDelete != nil {
		b.beforeDelete()
	}
	return b.FakeBucket.DeleteObjects(ctx, bucket, versions)
}

func (b *teardownHookBucket) DeleteBucket(ctx context.Context, bucket string) error {
	if b.beforeDelete != nil {
		b.beforeDelete()
	}
	return b.FakeBucket.DeleteBucket(ctx, bucket)
}

// failSecondGetBucket fails the second object download, leaving the partial
// backup directory behind.
type failSecondGetBucket struct {
	*fakes.FakeBucket
	gets int
}

func (b *failSecondGetBucket) GetObject(ctx context.Context, bucket, key, versionID string) (awsapi.ObjectMeta, []byte, error) {
	b.gets++
	if b.gets == 2 {
		return awsapi.ObjectMeta{}, nil, awsapi.ErrAccessDenied
	}
	return b.FakeBucket.GetObject(ctx, bucket, key, versionID)
}

func TestTeardownBacksUpEveryVersionBeforeDeleting(t *testing.T) {
	backupRoot := t.TempDir()
	t.Setenv(state.EnvBackupDir, backupRoot)
	t.Setenv(allowDestroyEnv, "1")
	base := seededBucket(t)
	seedTeardownBucket(t, base)
	var backupErr string
	bucket := &teardownHookBucket{FakeBucket: base}
	bucket.beforeDelete = func() {
		if backupErr != "" {
			return
		}
		backupErr = checkTeardownBackupReady(backupRoot)
	}
	var stderr bytes.Buffer

	result, err := state.Teardown(context.Background(), bucket, teardownConfig(), state.TeardownOptions{
		Approval: state.Approval{Resource: testBucket, Confirmed: true},
		Stderr:   &stderr,
	})
	if err != nil {
		t.Fatalf("Teardown: %v", err)
	}
	if backupErr != "" {
		t.Fatalf("backup was not complete before delete: %s", backupErr)
	}
	assertTeardownResult(t, result, 12, 2, backupRoot)
	assertTeardownBackupContents(t, result.BackupPath, 12, 2)
	assertTeardownDeleteCalls(t, base)
	assertTeardownSummary(t, stderr.String(), result.BackupPath, "12", "2")
}

func checkTeardownBackupReady(backupRoot string) string {
	dirs, _ := filepath.Glob(filepath.Join(backupRoot, testBucket+"-teardown-*"))
	if len(dirs) != 1 {
		return fmt.Sprintf("backup directories = %v, want one", dirs)
	}
	entries, err := os.ReadDir(dirs[0])
	if err != nil {
		return fmt.Sprintf("read backup directory: %v", err)
	}
	objects, index := 0, false
	for _, entry := range entries {
		switch {
		case entry.Name() == teardownIndexFile:
			index = true
		case strings.HasSuffix(entry.Name(), ".obj"):
			objects++
		}
	}
	if objects != 12 || !index {
		return fmt.Sprintf("backup holds %d object files and index=%t before delete, want 12 and index.json", objects, index)
	}
	return ""
}

func assertTeardownResult(t *testing.T, result state.TeardownResult, versions, markers int, backupRoot string) {
	t.Helper()
	if result.VersionsDeleted != versions || result.DeleteMarkersDeleted != markers {
		t.Errorf("counts = %d versions/%d delete markers, want %d/%d",
			result.VersionsDeleted, result.DeleteMarkersDeleted, versions, markers)
	}
	if !result.BucketDeleted {
		t.Error("BucketDeleted = false, want true")
	}
	wantPrefix := filepath.Join(backupRoot, testBucket+"-teardown-")
	if !strings.HasPrefix(result.BackupPath, wantPrefix) {
		t.Errorf("backup path = %q, want it under %q", result.BackupPath, wantPrefix)
	}
}

func assertTeardownBackupContents(t *testing.T, backupPath string, versions, markers int) {
	t.Helper()
	assertPrivateDir(t, backupPath)
	index := readTeardownIndex(t, backupPath)
	assertTeardownIndexHeader(t, index, versions, markers)
	assertTeardownObjectFiles(t, backupPath, versions)
	assertTeardownIndexObjects(t, backupPath, index, versions, markers)
}

func readTeardownIndex(t *testing.T, backupPath string) state.TeardownIndex {
	t.Helper()
	data, readErr := os.ReadFile(filepath.Join(backupPath, teardownIndexFile)) //nolint:gosec // test reads its own backup.
	if readErr != nil {
		t.Fatalf("read teardown index: %v", readErr)
	}
	var index state.TeardownIndex
	if err := json.Unmarshal(data, &index); err != nil {
		t.Fatalf("decode teardown index: %v", err)
	}
	return index
}

func assertTeardownIndexHeader(t *testing.T, index state.TeardownIndex, versions, markers int) {
	t.Helper()
	if index.SchemaVersion != 1 || index.Bucket != testBucket || index.Region != "us-east-1" {
		t.Errorf("index header = %+v, want schema 1, bucket %s and region us-east-1", index, testBucket)
	}
	if index.StartedAt.IsZero() || index.FinishedAt.IsZero() {
		t.Errorf("index timestamps = %v / %v, want both set", index.StartedAt, index.FinishedAt)
	}
	if len(index.Objects) != versions+markers {
		t.Errorf("index objects = %d, want %d", len(index.Objects), versions+markers)
	}
}

func assertTeardownObjectFiles(t *testing.T, backupPath string, versions int) {
	t.Helper()
	fileName := regexp.MustCompile(`^[0-9a-f]{12}-.+\.obj$`)
	entries, readErr := os.ReadDir(backupPath)
	if readErr != nil {
		t.Fatalf("read teardown backup: %v", readErr)
	}
	objFiles := 0
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".obj") {
			continue
		}
		objFiles++
		if !fileName.MatchString(entry.Name()) {
			t.Errorf("backup file %q does not match <key-sha256-short>-<versionID>.obj", entry.Name())
		}
		assertPrivateFile(t, filepath.Join(backupPath, entry.Name()))
	}
	if objFiles != versions {
		t.Errorf("object files = %d, want %d", objFiles, versions)
	}
}

func assertTeardownIndexObjects(t *testing.T, backupPath string, index state.TeardownIndex, versions, markers int) {
	t.Helper()
	live, deleteMarkers := 0, 0
	for _, object := range index.Objects {
		if object.DeleteMarker {
			deleteMarkers++
			assertTeardownDeleteMarker(t, backupPath, object)
			continue
		}
		live++
		if object.SHA256 == "" || object.Size <= 0 || object.ETag == "" {
			t.Errorf("live object %s = %+v, want sha256, etag and size", object.VersionID, object)
		}
	}
	if live != versions || deleteMarkers != markers {
		t.Errorf("live/delete markers = %d/%d, want %d/%d", live, deleteMarkers, versions, markers)
	}
}

func assertTeardownDeleteMarker(t *testing.T, backupPath string, object state.TeardownObject) {
	t.Helper()
	if object.SHA256 != "" {
		t.Errorf("delete marker %s has sha256 %q, want empty", object.VersionID, object.SHA256)
	}
	matches, _ := filepath.Glob(filepath.Join(backupPath, "*-"+object.VersionID+".obj"))
	if len(matches) != 0 {
		t.Errorf("delete marker %s wrote files %v, want none", object.VersionID, matches)
	}
}

func assertTeardownDeleteCalls(t *testing.T, bucket *fakes.FakeBucket) {
	t.Helper()
	mutating := bucket.MutatingCalls()
	want := []string{"DeleteObjects " + testBucket, "DeleteBucket " + testBucket}
	if !slices.Equal(mutating, want) {
		t.Errorf("mutating calls = %v, want only %v", mutating, want)
	}
}

func assertTeardownSummary(t *testing.T, summary, backupPath, versions, markers string) {
	t.Helper()
	for _, want := range []string{backupPath, versions, markers} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary %q does not mention %q", summary, want)
		}
	}
}

func TestTeardownListedBucketsIndexTheExactSchema(t *testing.T) {
	backupRoot := t.TempDir()
	t.Setenv(state.EnvBackupDir, backupRoot)
	t.Setenv(allowDestroyEnv, "1")
	bucket := seededBucket(t)
	seedTeardownBucket(t, bucket)

	result, err := state.Teardown(context.Background(), bucket, teardownConfig(), state.TeardownOptions{
		Approval: state.Approval{Resource: testBucket, Confirmed: true},
	})
	if err != nil {
		t.Fatalf("Teardown: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(result.BackupPath, teardownIndexFile)) //nolint:gosec // test reads its own backup.
	if err != nil {
		t.Fatalf("read index: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("decode index: %v", err)
	}
	for _, field := range []string{"schema_version", "bucket", "region", "started_at", "finished_at", "objects"} {
		if _, ok := raw[field]; !ok {
			t.Errorf("index is missing field %q", field)
		}
	}
	objects, ok := raw["objects"].([]any)
	if !ok || len(objects) == 0 {
		t.Fatalf("index objects = %v, want entries", raw["objects"])
	}
	first, ok := objects[0].(map[string]any)
	if !ok {
		t.Fatalf("index object is not a map: %v", objects[0])
	}
	for _, field := range []string{"key", "version_id", "etag", "size", "sha256", "delete_marker"} {
		if _, ok := first[field]; !ok {
			t.Errorf("index object is missing field %q: %v", field, first)
		}
	}
}

func TestTeardownDownloadFailureExitsFourAndLeavesPartialBackup(t *testing.T) {
	backupRoot := t.TempDir()
	t.Setenv(state.EnvBackupDir, backupRoot)
	t.Setenv(allowDestroyEnv, "1")
	base := seededBucket(t)
	base.SeedObjectVersion(testBucket, testKey, awsapi.ObjectVersion{VersionID: "v1", LastModified: time.Now().UTC()}, []byte("one"))
	base.SeedObjectVersion(testBucket, testKey, awsapi.ObjectVersion{VersionID: "v2", LastModified: time.Now().UTC().Add(time.Minute)}, []byte("two"))
	base.SeedObjectVersion(testBucket, testKey, awsapi.ObjectVersion{VersionID: "v3", LastModified: time.Now().UTC().Add(2 * time.Minute)}, []byte("three"))
	bucket := &failSecondGetBucket{FakeBucket: base}

	_, err := state.Teardown(context.Background(), bucket, teardownConfig(), state.TeardownOptions{
		Approval: state.Approval{Resource: testBucket, Confirmed: true},
	})

	requireExitCode(t, err, exitcode.AWS)
	if !strings.Contains(err.Error(), "access denied") {
		t.Errorf("error = %q, want the download failure", err)
	}
	if calls := base.MutatingCalls(); len(calls) != 0 {
		t.Errorf("failed download issued mutating calls %v, want none", calls)
	}
	dirs, _ := filepath.Glob(filepath.Join(backupRoot, testBucket+"-teardown-*"))
	if len(dirs) != 1 {
		t.Fatalf("partial backup directories = %v, want one", dirs)
	}
	files, _ := filepath.Glob(filepath.Join(dirs[0], "*.obj"))
	if len(files) != 1 {
		t.Errorf("partial backup files = %v, want the one downloaded before the failure", files)
	}
	if _, statErr := os.Stat(filepath.Join(dirs[0], teardownIndexFile)); statErr == nil {
		t.Error("a failed backup wrote index.json, want no complete index")
	}
}

func TestTeardownEmptyBucketDeletesOnlyTheBucketAfterHeadCheck(t *testing.T) {
	backupRoot := t.TempDir()
	t.Setenv(state.EnvBackupDir, backupRoot)
	t.Setenv(allowDestroyEnv, "1")
	bucket := seededBucket(t)

	result, err := state.Teardown(context.Background(), bucket, teardownConfig(), state.TeardownOptions{
		Approval: state.Approval{Resource: testBucket, Confirmed: true},
	})
	if err != nil {
		t.Fatalf("Teardown: %v", err)
	}
	if result.VersionsDeleted != 0 || result.DeleteMarkersDeleted != 0 || !result.BucketDeleted {
		t.Errorf("empty teardown result = %+v, want zero counts and a deleted bucket", result)
	}
	if mutating := bucket.MutatingCalls(); !slices.Equal(mutating, []string{"DeleteBucket " + testBucket}) {
		t.Errorf("mutating calls = %v, want only DeleteBucket", mutating)
	}
	if !slices.Contains(bucket.Calls, "HeadBucket "+testBucket) {
		t.Errorf("calls = %v, want HeadBucket before deleting the bucket", bucket.Calls)
	}
}

// missingHeadBucket lists no versions but reports the bucket as missing.
type missingHeadBucket struct {
	*fakes.FakeBucket
}

func (b *missingHeadBucket) ListObjectVersions(ctx context.Context, bucket, prefix string) ([]awsapi.ObjectVersion, error) {
	b.Record("ListObjectVersions", bucket, prefix)
	return nil, nil
}

func (b *missingHeadBucket) HeadBucket(ctx context.Context, bucket string) error {
	b.Record("HeadBucket", bucket)
	return awsapi.ErrNotFound
}

func TestTeardownEmptyBucketThatDoesNotExistDeletesNothing(t *testing.T) {
	backupRoot := t.TempDir()
	t.Setenv(state.EnvBackupDir, backupRoot)
	t.Setenv(allowDestroyEnv, "1")
	bucket := &missingHeadBucket{FakeBucket: &fakes.FakeBucket{}}

	result, err := state.Teardown(context.Background(), bucket, teardownConfig(), state.TeardownOptions{
		Approval: state.Approval{Resource: testBucket, Confirmed: true},
	})
	if err != nil {
		t.Fatalf("Teardown: %v", err)
	}
	if result.BucketDeleted {
		t.Error("BucketDeleted = true for a bucket HeadBucket reported missing")
	}
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("mutating calls = %v, want none", calls)
	}
}

func TestTeardownDeniedApprovalIssuesNoDelete(t *testing.T) {
	backupRoot := t.TempDir()
	t.Setenv(state.EnvBackupDir, backupRoot)
	t.Setenv(allowDestroyEnv, "")
	bucket := seededBucket(t)
	bucket.SeedObject(testBucket, testKey, []byte("state"))

	_, err := state.Teardown(context.Background(), bucket, teardownConfig(), state.TeardownOptions{
		Approval: state.Approval{Resource: testBucket, Confirmed: true},
	})

	requireExitCode(t, err, exitcode.Usage)
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("denied teardown issued mutating calls %v, want none", calls)
	}
}

func TestTeardownInteractiveMismatchExitsTwoWithoutDelete(t *testing.T) {
	backupRoot := t.TempDir()
	t.Setenv(state.EnvBackupDir, backupRoot)
	t.Setenv(allowDestroyEnv, "")
	bucket := seededBucket(t)
	bucket.SeedObject(testBucket, testKey, []byte("state"))
	var out bytes.Buffer

	_, err := state.Teardown(context.Background(), bucket, teardownConfig(), state.TeardownOptions{
		Approval: state.Approval{
			Resource:    testBucket,
			Prompt:      "confirm teardown: ",
			Stdin:       strings.NewReader("wrong\n"),
			Stdout:      &out,
			Interactive: true,
		},
	})

	requireExitCode(t, err, exitcode.Usage)
	if !strings.Contains(err.Error(), "approval aborted") {
		t.Errorf("error = %q, want the approval abort", err)
	}
	if !strings.Contains(out.String(), "confirm teardown: ") {
		t.Errorf("prompt output = %q, want the interactive prompt", out.String())
	}
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("aborted teardown issued mutating calls %v, want none", calls)
	}
}

func TestTeardownDryRunListsAndDownloadsNothing(t *testing.T) {
	backupRoot := t.TempDir()
	t.Setenv(state.EnvBackupDir, backupRoot)
	t.Setenv(allowDestroyEnv, "1")
	bucket := seededBucket(t)
	seedTeardownBucket(t, bucket)
	var stderr bytes.Buffer

	result, err := state.Teardown(context.Background(), bucket, teardownConfig(), state.TeardownOptions{
		DryRun:   true,
		Approval: state.Approval{Resource: testBucket, Confirmed: true},
		Stderr:   &stderr,
	})
	if err != nil {
		t.Fatalf("dry-run Teardown: %v", err)
	}
	if result.VersionsDeleted != 12 || result.DeleteMarkersDeleted != 2 || result.BucketDeleted {
		t.Errorf("dry-run result = %+v, want 12/2 counts and no deleted bucket", result)
	}
	if !strings.HasPrefix(result.BackupPath, filepath.Join(backupRoot, testBucket+"-teardown-")) {
		t.Errorf("dry-run backup path = %q, want the path that would be used", result.BackupPath)
	}
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("dry-run issued mutating calls %v, want none", calls)
	}
	for _, call := range bucket.Calls {
		if strings.HasPrefix(call, "GetObject") {
			t.Errorf("dry-run downloaded an object: %v", bucket.Calls)
		}
	}
	if entries, err := os.ReadDir(backupRoot); err != nil || len(entries) != 0 {
		t.Errorf("dry-run wrote backup root entries %v (err %v), want none", entries, err)
	}
	assertTeardownSummary(t, stderr.String(), result.BackupPath, "12", "2")
}

func TestTeardownGoReferencesNoIAMOrKMSMethodAndOnlyTeardownDeletes(t *testing.T) {
	iamMethods, kmsMethods := portMethodNames(t, "../awsapi/ports.go", "IAMAPI", "KMSAPI")
	if len(iamMethods) == 0 || len(kmsMethods) == 0 {
		t.Fatal("the AST scan did not find the IAM and KMS port methods")
	}
	assertNoPortMethodSelectors(t, selectorNames(t, "teardown.go"), iamMethods, kmsMethods)
	assertOnlyTeardownDeleteCalls(t, callSelectorNames(t, "teardown.go"))
}

func assertNoPortMethodSelectors(t *testing.T, selectors []string, iamMethods, kmsMethods map[string]bool) {
	t.Helper()
	for _, name := range selectors {
		if iamMethods[name] || kmsMethods[name] {
			t.Errorf("teardown.go references the IAM/KMS port method %s, want none", name)
		}
	}
}

func assertOnlyTeardownDeleteCalls(t *testing.T, calls []string) {
	t.Helper()
	var deletes []string
	for _, name := range calls {
		if !strings.HasPrefix(name, "Delete") && name != "ScheduleKeyDeletion" {
			continue
		}
		deletes = append(deletes, name)
		if name != "DeleteObjects" && name != "DeleteBucket" {
			t.Errorf("teardown.go calls the forbidden delete selector %s", name)
		}
	}
	for _, wanted := range []string{"DeleteObjects", "DeleteBucket"} {
		if !slices.Contains(deletes, wanted) {
			t.Errorf("teardown.go delete selectors = %v, want %s", deletes, wanted)
		}
	}
}

func portMethodNames(t *testing.T, path string, interfaces ...string) (map[string]bool, map[string]bool) {
	t.Helper()
	file := parseGoFile(t, path)
	found := map[string]map[string]bool{}
	for _, decl := range file.Decls {
		collectInterfaceMethods(decl, found)
	}
	return found[interfaces[0]], found[interfaces[1]]
}

func parseGoFile(t *testing.T, path string) *ast.File {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return file
}

func collectInterfaceMethods(decl ast.Decl, found map[string]map[string]bool) {
	gen, ok := decl.(*ast.GenDecl)
	if !ok {
		return
	}
	for _, spec := range gen.Specs {
		collectInterfaceSpec(spec, found)
	}
}

func collectInterfaceSpec(spec ast.Spec, found map[string]map[string]bool) {
	typeSpec, ok := spec.(*ast.TypeSpec)
	if !ok {
		return
	}
	iface, ok := typeSpec.Type.(*ast.InterfaceType)
	if !ok {
		return
	}
	methods := map[string]bool{}
	for _, field := range iface.Methods.List {
		for _, name := range field.Names {
			methods[name.Name] = true
		}
	}
	found[typeSpec.Name.Name] = methods
}

func selectorNames(t *testing.T, path string) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	var names []string
	ast.Inspect(file, func(node ast.Node) bool {
		if selector, ok := node.(*ast.SelectorExpr); ok {
			names = append(names, selector.Sel.Name)
		}
		return true
	})
	return names
}

// callSelectorNames returns the method names of every call expression.
func callSelectorNames(t *testing.T, path string) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	var names []string
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		if selector, ok := call.Fun.(*ast.SelectorExpr); ok {
			names = append(names, selector.Sel.Name)
		}
		return true
	})
	return names
}
