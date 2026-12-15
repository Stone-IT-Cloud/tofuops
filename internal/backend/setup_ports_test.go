package backend

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// lockFile is the one file allowed to delete anything: it releases the lock
// object through DeleteObject and nothing else.
const lockFile = "lock.go"

// scannedExtension and testSuffix select the non-test Go sources of the package.
const (
	scannedExtension = ".go"
	testFileSuffix   = "_test.go"
)

// deleteSelectors parses one Go source and returns every selector name that
// begins with Delete or schedules a KMS key deletion, in source order.
func deleteSelectors(name string, src []byte) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		return nil, err
	}
	var found []string
	ast.Inspect(file, func(node ast.Node) bool {
		selector, ok := node.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if strings.HasPrefix(selector.Sel.Name, "Delete") || selector.Sel.Name == "ScheduleKeyDeletion" {
			found = append(found, selector.Sel.Name)
		}
		return true
	})
	return found, nil
}

// packageSources returns the non-test Go files of the backend package keyed by
// file name.
func packageSources(t *testing.T) map[string][]byte {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read the backend package directory: %v", err)
	}
	sources := map[string][]byte{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || filepath.Ext(name) != scannedExtension || strings.HasSuffix(name, testFileSuffix) {
			continue
		}
		src, readErr := os.ReadFile(name) //nolint:gosec // the test reads the package's own sources.
		if readErr != nil {
			t.Fatalf("read %s: %v", name, readErr)
		}
		sources[name] = src
	}
	if len(sources) == 0 {
		t.Fatal("no Go source found in the backend package; the test is looking in the wrong directory")
	}
	return sources
}

func TestSetupPackageHasNoDeleteCallOutsideTheLockRelease(t *testing.T) {
	scanned := []string{"setup.go", "policy.go", "desired.go", "reconciler.go", "iam_docs.go", "setup_identity.go", lockFile}
	sources := packageSources(t)
	for _, name := range scanned {
		if _, ok := sources[name]; !ok {
			t.Errorf("%s is missing from the backend package", name)
		}
	}
	deletes := 0
	for _, name := range slices.Sorted(maps.Keys(sources)) {
		selectors, err := deleteSelectors(name, sources[name])
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, sel := range selectors {
			deletes++
			if name != lockFile {
				t.Errorf("%s references %s: setup issues no delete call outside the lock release", name, sel)
			}
			if name == lockFile && sel != "DeleteObject" {
				t.Errorf("%s references %s, want only DeleteObject for the lock release", name, sel)
			}
		}
	}
	if deletes == 0 {
		t.Error("the scan found no delete selector at all; it is not reading the package sources")
	}
}

func TestDeleteSelectorScanReportsAFixtureDeleteCall(t *testing.T) {
	src := []byte(`package backend

import "context"

type bucketAPI interface {
	DeleteObject(ctx context.Context, bucket, key, versionID string) error
}

func bad(ctx context.Context, bucket bucketAPI, name string) {
	_ = bucket.DeleteObject(ctx, name, "k", "")
	_ = bucket.DeleteBucket(ctx, name)
	_ = bucket.ScheduleKeyDeletion(ctx, "k")
	_ = bucket.HeadObject(ctx, name, "k", "")
}
`)

	selectors, err := deleteSelectors("setup.go", src)
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}

	want := []string{"DeleteObject", "DeleteBucket", "ScheduleKeyDeletion"}
	if !slices.Equal(selectors, want) {
		t.Errorf("selectors = %v, want %v", selectors, want)
	}
}

func TestDeleteSelectorScanReportsAnUnparsableSource(t *testing.T) {
	if _, err := deleteSelectors("setup.go", []byte("package backend\nfunc broken(")); err == nil {
		t.Error("deleteSelectors accepted a source that does not parse")
	}
}
