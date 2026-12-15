package hclrepo_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/hclrepo"
)

func fixture(name string) string { return filepath.Join("testdata", name) }

func loadFixture(t *testing.T, name string) *hclrepo.Repo {
	t.Helper()
	repo, err := hclrepo.Load(fixture(name), "tf", "envs")
	if err != nil {
		t.Fatalf("Load(%s): %v", name, err)
	}
	return repo
}

func TestLoadReadsTheS3Backend(t *testing.T) {
	repo := loadFixture(t, "s3")

	backend := repo.Backend
	if !backend.Found || backend.Remote {
		t.Fatalf("Backend = %+v, want a found s3 backend", backend)
	}
	cases := map[string][2]string{
		"Bucket":             {backend.Bucket, "linia-tfstate-123456789012"},
		"Key":                {backend.Key, "terraform.tfstate"},
		"Region":             {backend.Region, "us-east-1"},
		"WorkspaceKeyPrefix": {backend.WorkspaceKeyPrefix, "linia"},
		"SourceFile":         {backend.SourceFile, "main.tf"},
	}
	for name, pair := range cases {
		if pair[0] != pair[1] {
			t.Errorf("%s = %q, want %q", name, pair[0], pair[1])
		}
	}
	if !backend.UseLockfile || !backend.Encrypt {
		t.Errorf("Backend = %+v, want UseLockfile and Encrypt", backend)
	}
}

func TestLoadDetectsARemoteBackend(t *testing.T) {
	repo := loadFixture(t, "remote")

	if !repo.Backend.Found || !repo.Backend.Remote {
		t.Errorf("Backend = %+v, want Found and Remote", repo.Backend)
	}
	if repo.RequiredVersion != "~> 1.13" {
		t.Errorf("RequiredVersion = %q, want ~> 1.13", repo.RequiredVersion)
	}
}

func TestLoadCollectsResources(t *testing.T) {
	repo := loadFixture(t, "s3")

	want := []string{"aws_lambda_function.api", "aws_s3_bucket.site", "terraform_data.marker"}
	var got []string
	for _, res := range repo.Resources {
		got = append(got, res.Address)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("resource addresses = %v, want %v", got, want)
	}
	if got := repo.DeclaredTypes(); !slices.Equal(got, []string{"aws_lambda_function", "aws_s3_bucket", "terraform_data"}) {
		t.Errorf("DeclaredTypes = %v", got)
	}
}

func TestLoadReadsResourceCountForEachAndLiterals(t *testing.T) {
	repo := loadFixture(t, "s3")

	site := mustResource(t, repo, "aws_s3_bucket.site")
	if !site.HasCount || site.HasForEach {
		t.Errorf("aws_s3_bucket.site count=%v foreach=%v, want count only", site.HasCount, site.HasForEach)
	}
	if site.Literal["bucket"] != "linia-site" || site.Type != "aws_s3_bucket" || site.Name != "site" {
		t.Errorf("aws_s3_bucket.site = %+v", site)
	}
	if site.SourceFile != "main.tf" || site.Line == 0 {
		t.Errorf("source = %s:%d, want main.tf with a line", site.SourceFile, site.Line)
	}

	lambda := mustResource(t, repo, "aws_lambda_function.api")
	if !lambda.HasForEach || lambda.HasCount {
		t.Errorf("aws_lambda_function.api count=%v foreach=%v, want for_each only", lambda.HasCount, lambda.HasForEach)
	}
	if !slices.Equal(lambda.ForEachKeys, []string{"a", "b"}) {
		t.Errorf("ForEachKeys = %v, want [a b]", lambda.ForEachKeys)
	}
	if lambda.Literal["function_name"] != "linia-api" {
		t.Errorf("function_name = %q", lambda.Literal["function_name"])
	}
}

func mustResource(t *testing.T, repo *hclrepo.Repo, addr string) hclrepo.ResourceDecl {
	t.Helper()
	res, ok := repo.ResourceByAddress(addr)
	if !ok {
		t.Fatalf("ResourceByAddress(%s) = false", addr)
	}
	return res
}

func TestLoadCollectsSensitiveVariables(t *testing.T) {
	repo := loadFixture(t, "s3")

	if got := repo.SensitiveVariables(); !slices.Equal(got, []string{"db_password", "sentry_dsn"}) {
		t.Errorf("SensitiveVariables = %v", got)
	}
	decls := map[string]hclrepo.VariableDecl{}
	for _, v := range repo.Variables {
		decls[v.Name] = v
	}
	if !decls["sentry_dsn"].Sensitive || decls["sentry_dsn"].HasDefault {
		t.Errorf("sentry_dsn = %+v, want sensitive without default", decls["sentry_dsn"])
	}
	if got := decls["lambda_memory_size"].DefaultRaw; got != "512" {
		t.Errorf("lambda_memory_size DefaultRaw = %q, want 512", got)
	}
	if !decls["lambda_memory_size"].HasType {
		t.Error("lambda_memory_size HasType = false, want true")
	}
}

func TestLoadReadsEncryptionAndVersion(t *testing.T) {
	repo := loadFixture(t, "s3")
	if !repo.Encryption.HasBlock || !repo.Encryption.HasState || !repo.Encryption.HasPlan {
		t.Errorf("Encryption = %+v, want every field true", repo.Encryption)
	}
	if repo.RequiredVersion != ">= 1.15.8" {
		t.Errorf("RequiredVersion = %q, want >= 1.15.8", repo.RequiredVersion)
	}

	partial := loadFixture(t, "noenc")
	if !partial.Encryption.HasBlock || !partial.Encryption.HasState || partial.Encryption.HasPlan {
		t.Errorf("noenc Encryption = %+v, want plan false", partial.Encryption)
	}
	missing := loadFixture(t, "remote")
	if missing.Encryption.HasBlock {
		t.Errorf("remote Encryption = %+v, want no block", missing.Encryption)
	}
}

func TestLoadReadsLockHostsAndGitignore(t *testing.T) {
	legacy := loadFixture(t, "s3")
	if !slices.Contains(legacy.LockHosts, "registry.terraform.io") {
		t.Errorf("LockHosts = %v, want registry.terraform.io", legacy.LockHosts)
	}
	if !slices.Contains(legacy.Gitignore, "*.tfstate") || !slices.Contains(legacy.Gitignore, ".terraform/") {
		t.Errorf("Gitignore = %v, want the fixture patterns", legacy.Gitignore)
	}
	for _, pattern := range legacy.Gitignore {
		if strings.HasPrefix(pattern, "#") {
			t.Errorf("Gitignore kept a comment line %q", pattern)
		}
	}

	migrated := loadFixture(t, "migrated")
	if !slices.Contains(migrated.LockHosts, "registry.opentofu.org") {
		t.Errorf("LockHosts = %v, want registry.opentofu.org", migrated.LockHosts)
	}
}

func TestLoadReadsTheLockFileFromTFDir(t *testing.T) {
	cases := []struct {
		name  string
		tfDir string
	}{
		{name: "root tf_dir", tfDir: "."},
		{name: "subdirectory tf_dir", tfDir: "tf"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, filepath.Join(root, tc.tfDir, "main.tf"), "terraform {\n  required_version = \">= 1.13.0\"\n}\n")
			writeTestFile(t, filepath.Join(root, tc.tfDir, ".terraform.lock.hcl"),
				"provider \"registry.opentofu.org/hashicorp/aws\" {\n  version = \"5.100.0\"\n}\n")

			repo, err := hclrepo.Load(root, tc.tfDir, "envs")
			if err != nil {
				t.Fatalf("Load(tf_dir %s): %v", tc.tfDir, err)
			}
			if !slices.Contains(repo.LockHosts, "registry.opentofu.org") {
				t.Errorf("LockHosts = %v, want registry.opentofu.org from %s/.terraform.lock.hcl", repo.LockHosts, tc.tfDir)
			}
		})
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestLoadReportsSyntaxErrorsWithFileAndLine(t *testing.T) {
	_, err := hclrepo.Load(fixture("broken"), "tf", "envs")

	if err == nil {
		t.Fatal("Load(broken) succeeded, want a syntax error")
	}
	for _, want := range []string{"main.tf", "line"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
	var coded *exitcode.Error
	if !errors.As(err, &coded) || coded.Code != exitcode.Usage {
		t.Errorf("error is not a usage error (exit 2): %v", err)
	}
}

func TestLoadReadsTfvars(t *testing.T) {
	repo := loadFixture(t, "s3")

	dev, err := repo.Tfvars("dev")
	if err != nil {
		t.Fatalf("Tfvars(dev): %v", err)
	}
	if !dev.Exists || dev.StackValue != "dev" {
		t.Errorf("dev Tfvars = %+v, want Exists and StackValue dev", dev)
	}
	if dev.Attributes["lambda_memory_size"] != "1024" {
		t.Errorf("Attributes = %v, want lambda_memory_size 1024", dev.Attributes)
	}

	prod, err := repo.Tfvars("prod")
	if err != nil {
		t.Fatalf("Tfvars(prod): %v", err)
	}
	if prod.StackValue != "prod" {
		t.Errorf("prod StackValue = %q, want prod", prod.StackValue)
	}

	missing, err := repo.Tfvars("qa")
	if err != nil {
		t.Fatalf("Tfvars(qa): %v", err)
	}
	if missing.Exists {
		t.Errorf("qa Tfvars = %+v, want Exists false", missing)
	}
}

func TestTfvarsFallsBackToEnvAndEnvironmentKeys(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "tf", "envs", "dev.tfvars"), "env = \"staging\"\ncount = 3\nflag = true\n")
	repo := &hclrepo.Repo{Root: dir, TFDir: "tf", EnvsDir: "envs"}

	tfvars, err := repo.Tfvars("dev")
	if err != nil {
		t.Fatalf("Tfvars(dev): %v", err)
	}

	if tfvars.StackValue != "staging" {
		t.Errorf("StackValue = %q, want the env value", tfvars.StackValue)
	}
	if tfvars.Attributes["count"] != "3" || tfvars.Attributes["flag"] != "true" {
		t.Errorf("Attributes = %v, want the literal number and bool", tfvars.Attributes)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil { //nolint:gosec // test fixture path.
		t.Fatalf("write %s: %v", path, err)
	}
}
