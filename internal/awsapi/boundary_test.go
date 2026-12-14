package awsapi_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	sdkServicePrefix = "github.com/aws/aws-sdk-go-v2/service"
	sdkPrefix        = "github.com/aws/"
)

func TestOnlyAwsapiImportsAWSSDKServiceClients(t *testing.T) {
	root := repoRoot(t)
	imports := collectImports(t, root, func(rel string) bool {
		return !strings.HasPrefix(rel, "internal/awsapi/")
	})
	if len(imports) == 0 {
		t.Fatal("no Go files outside internal/awsapi were scanned; the repository root is wrong")
	}
	for file, paths := range imports {
		for _, path := range paths {
			if path == sdkServicePrefix || strings.HasPrefix(path, sdkServicePrefix+"/") {
				t.Errorf("%s imports %s; only internal/awsapi may import AWS SDK service clients", file, path)
			}
		}
	}
}

func TestFakesDoNotImportTheAWSSDK(t *testing.T) {
	root := repoRoot(t)
	fakes := collectImports(t, root, func(rel string) bool {
		return strings.HasPrefix(rel, "internal/awsapi/fakes/")
	})
	if len(fakes) == 0 {
		t.Fatal("no Go files were found under internal/awsapi/fakes")
	}
	for file, paths := range fakes {
		for _, path := range paths {
			if strings.HasPrefix(path, sdkPrefix) {
				t.Errorf("%s imports %s; the in-memory fakes must stay free of the AWS SDK", file, path)
			}
		}
	}
}

// collectImports parses the imports of every Go file that keep accepts, keyed
// by its repository-relative path.
func collectImports(t *testing.T, root string, keep func(rel string) bool) map[string][]string {
	t.Helper()
	fset := token.NewFileSet()
	found := map[string][]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if skipDir(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(entry.Name(), ".go") {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		if !keep(rel) {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			return parseErr
		}
		for _, spec := range file.Imports {
			found[rel] = append(found[rel], strings.Trim(spec.Path.Value, `"`))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return found
}

func skipDir(name string) bool {
	switch name {
	case ".git", ".terraform", "bin", "dist", "node_modules", "testdata", "vendor":
		return true
	}
	return false
}

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve the repository root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("repository root %s has no go.mod: %v", root, err)
	}
	return root
}
