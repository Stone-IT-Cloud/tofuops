package guard

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

const (
	guardBucket    = "linia-tfstate-454334563305"
	guardAccount   = "454334563305"
	guardRegion    = "us-east-1"
	guardDevKey    = "tofuops/dev/terraform.tfstate"
	guardProdKey   = "tofuops/prod/terraform.tfstate"
	guardConfigDoc = `schema_version: 1
project: linia
account_id: "454334563305"
region: us-east-1
state:
  prefix: tofuops
envs: [dev, prod]
github:
  org: Stone-IT-Cloud
  repo: linia
`
	guardLockfileTF = `terraform {
  required_version = ">= 1.13.0"

  backend "s3" {
    bucket       = "linia-tfstate-454334563305"
    key          = "terraform.tfstate"
    region       = "us-east-1"
    use_lockfile = true
    encrypt      = true
  }
}
`
	guardNoLockfileTF = `terraform {
  backend "s3" {
    bucket       = "linia-tfstate-454334563305"
    key          = "terraform.tfstate"
    region       = "us-east-1"
    use_lockfile = false
    encrypt      = true
  }
}
`
)

// guardFixture is a throwaway OpenTofu repository with a configuration, a
// backend, the dev and prod tfvars files and a fake bucket holding their state.
type guardFixture struct {
	root   string
	cfg    *config.Config
	bucket *fakes.FakeBucket
}

func newGuardFixture(t *testing.T) *guardFixture {
	t.Helper()
	root := t.TempDir()
	writeGuardFile(t, filepath.Join(root, "tofuops.yaml"), guardConfigDoc)
	writeGuardFile(t, filepath.Join(root, "tf", "main.tf"), guardLockfileTF)
	writeGuardFile(t, filepath.Join(root, "tf", "envs", "dev.tfvars"), "stack = \"dev\"\n")
	writeGuardFile(t, filepath.Join(root, "tf", "envs", "prod.tfvars"), "stack = \"prod\"\n")
	cfg, err := config.Load(filepath.Join(root, "tofuops.yaml"))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	bucket := &fakes.FakeBucket{}
	bucket.SeedBucket(guardBucket, guardRegion)
	bucket.SeedObject(guardBucket, guardDevKey, []byte(`{"version":4,"serial":1}`))
	bucket.SeedObject(guardBucket, guardProdKey, []byte(`{"version":4,"serial":1}`))
	return &guardFixture{root: root, cfg: cfg, bucket: bucket}
}

func writeGuardFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil { //nolint:gosec // test fixture path.
		t.Fatalf("write %s: %v", path, err)
	}
}

// tfvars returns the absolute path of the fixture tfvars file of env.
func (f *guardFixture) tfvars(env string) string {
	return filepath.Join(f.root, "tf", "envs", env+".tfvars")
}

// input builds a ResolveInput over the fixture repository.
func (f *guardFixture) input(envFlag string, environ []string, args ...string) ResolveInput {
	return ResolveInput{
		EnvFlag:  envFlag,
		Environ:  environ,
		RepoRoot: f.root,
		Config:   f.cfg,
		Bucket:   f.bucket,
		Args:     args,
	}
}

func wantGuardExit(t *testing.T, err error, code int) {
	t.Helper()
	if err == nil {
		t.Fatalf("Resolve succeeded, want exit %d", code)
	}
	var coded *exitcode.Error
	if !errors.As(err, &coded) {
		t.Fatalf("error %v is not an exitcode.Error, want exit %d", err, code)
	}
	if coded.Code != code {
		t.Fatalf("exit code = %d, want %d (%v)", coded.Code, code, err)
	}
}

func wantText(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("message %q does not contain %q", text, part)
		}
	}
}

func TestResolveUsesTheFlagOverTheEnvironment(t *testing.T) {
	fixture := newGuardFixture(t)
	environ := []string{"TOFUOPS_ENV=dev", "TOFU_TFVARS_FILE=" + fixture.tfvars("prod")}

	spec, err := Resolve(context.Background(), fixture.input("prod", environ))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if spec.Env != "prod" || spec.StateKey != guardProdKey || spec.TfvarsPath != fixture.tfvars("prod") {
		t.Errorf("spec = %+v, want the prod invocation", spec)
	}
}

func TestResolveFallsBackToTheEnvironment(t *testing.T) {
	fixture := newGuardFixture(t)
	environ := []string{"TOFUOPS_ENV=dev", "TOFU_TFVARS_FILE=" + fixture.tfvars("dev")}

	spec, err := Resolve(context.Background(), fixture.input("", environ))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if spec.Env != "dev" || spec.Workspace != "dev" || spec.TFWorkspaceEnv != "dev" {
		t.Errorf("spec = %+v, want the dev invocation", spec)
	}
	if spec.StateKey != guardDevKey || spec.TfDir != filepath.Join(fixture.root, "tf") {
		t.Errorf("spec = %+v, want the dev state key and absolute tf dir", spec)
	}
	if spec.RepoRoot != fixture.root {
		t.Errorf("RepoRoot = %q, want %q", spec.RepoRoot, fixture.root)
	}
}

// guardErrorCase is one invalid environment/tfvars invocation.
type guardErrorCase struct {
	name    string
	envFlag string
	environ func(f *guardFixture) []string
	mutate  func(t *testing.T, f *guardFixture)
	want    []string
}

func TestResolveRejectsBadEnvironmentsAndTfvars(t *testing.T) {
	for _, tc := range guardErrorCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newGuardFixture(t)
			if tc.mutate != nil {
				tc.mutate(t, fixture)
			}
			var environ []string
			if tc.environ != nil {
				environ = tc.environ(fixture)
			}

			_, err := Resolve(context.Background(), fixture.input(tc.envFlag, environ))

			wantGuardExit(t, err, exitcode.Usage)
			wantText(t, err.Error(), tc.want...)
		})
	}
}

// guardErrorCases returns the invalid environment and tfvars invocations.
func guardErrorCases(t *testing.T) []guardErrorCase {
	t.Helper()
	cases := guardEnvCases(t)
	return append(cases, guardTfvarsCases(t)...)
}

// guardEnvCases returns the cases that fail the environment check.
func guardEnvCases(t *testing.T) []guardErrorCase {
	t.Helper()
	return []guardErrorCase{
		{
			name: "missing environment",
			want: []string{"environment not set: pass --env or set TOFUOPS_ENV"},
		},
		{
			name:    "unknown environment",
			envFlag: "staging",
			want:    []string{`"staging"`, "dev, prod"},
		},
		{
			name:    "missing tfvars variable",
			envFlag: "dev",
			environ: func(*guardFixture) []string { return []string{"TOFUOPS_ENV=dev"} },
			want:    []string{"TOFU_TFVARS_FILE must be set to tf/envs/dev.tfvars"},
		},
	}
}

// guardTfvarsCases returns the cases that fail the tfvars checks.
func guardTfvarsCases(t *testing.T) []guardErrorCase {
	t.Helper()
	devTfvars := func(f *guardFixture) []string {
		return []string{"TOFU_TFVARS_FILE=" + f.tfvars("dev")}
	}
	return []guardErrorCase{
		{
			name:    "basename does not match the environment",
			envFlag: "dev",
			environ: func(f *guardFixture) []string {
				return []string{"TOFU_TFVARS_FILE=" + f.tfvars("prod")}
			},
			want: []string{"prod.tfvars", "environment dev"},
		},
		{
			name:    "tfvars outside the repository tfvars directory",
			envFlag: "dev",
			environ: func(*guardFixture) []string {
				path := filepath.Join(t.TempDir(), "dev.tfvars")
				writeGuardFile(t, path, "stack = \"dev\"\n")
				return []string{"TOFU_TFVARS_FILE=" + path}
			},
			want: []string{"outside the repository tfvars directory"},
		},
		{
			name:    "tfvars nested below the tfvars directory",
			envFlag: "dev",
			environ: func(f *guardFixture) []string {
				path := filepath.Join(f.root, "tf", "envs", "nested", "dev.tfvars")
				writeGuardFile(t, path, "stack = \"dev\"\n")
				return []string{"TOFU_TFVARS_FILE=" + path}
			},
			want: []string{"must be the repository tfvars file"},
		},
		{
			name:    "tfvars file missing",
			envFlag: "dev",
			environ: devTfvars,
			mutate: func(t *testing.T, f *guardFixture) {
				t.Helper()
				if err := os.Remove(f.tfvars("dev")); err != nil {
					t.Fatalf("remove tfvars: %v", err)
				}
			},
			want: []string{"does not exist"},
		},
		{
			name:    "declared stack differs from the environment",
			envFlag: "dev",
			environ: devTfvars,
			mutate: func(t *testing.T, f *guardFixture) {
				t.Helper()
				writeGuardFile(t, f.tfvars("dev"), "stack = \"prod\"\n")
			},
			want: []string{`"prod"`, "environment is dev"},
		},
	}
}

func TestResolveRejectsAMissingStateObject(t *testing.T) {
	fixture := newGuardFixture(t)
	fixture.bucket = &fakes.FakeBucket{}
	fixture.bucket.SeedBucket(guardBucket, guardRegion)
	environ := []string{"TOFU_TFVARS_FILE=" + fixture.tfvars("dev")}

	_, err := Resolve(context.Background(), fixture.input("dev", environ))

	wantGuardExit(t, err, exitcode.Usage)
	wantText(t, err.Error(),
		"state object tofuops/dev/terraform.tfstate is missing for env dev; import or restore the state before running tofu",
		"s3://linia-tfstate-454334563305/tofuops/dev/terraform.tfstate")
}

func TestResolveClassifiesStateReadFailuresAsAWSErrors(t *testing.T) {
	fixture := newGuardFixture(t)
	fixture.bucket.SetError("HeadObject", awsapi.ErrAccessDenied)
	environ := []string{"TOFU_TFVARS_FILE=" + fixture.tfvars("dev")}

	_, err := Resolve(context.Background(), fixture.input("dev", environ))

	wantGuardExit(t, err, exitcode.AWS)
	if !errors.Is(err, awsapi.ErrAccessDenied) {
		t.Errorf("error %v does not wrap the AWS sentinel", err)
	}
}

func TestResolveRefusesALockModeConflict(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(f *guardFixture)
		config string
		want   []string
	}{
		{
			name: "s3 lock mode without a lockfile",
			mutate: func(f *guardFixture) {
				writeGuardFile(t, filepath.Join(f.root, "tf", "main.tf"), guardNoLockfileTF)
			},
			config: guardConfigDoc,
			want:   []string{"lock.mode: s3", "use_lockfile = true", "tf/main.tf"},
		},
		{
			name: "dynamodb lock mode with a lockfile",
			config: `schema_version: 1
project: linia
account_id: "454334563305"
region: us-east-1
state:
  prefix: tofuops
envs: [dev]
lock:
  mode: dynamodb
  dynamodb_table: linia-locks
github:
  org: Stone-IT-Cloud
  repo: linia
`,
			want: []string{
				"tofuops.yaml sets lock.mode: dynamodb but tf/main.tf declares use_lockfile = true; remove use_lockfile or set lock.mode to s3",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newGuardFixture(t)
			if tc.mutate != nil {
				tc.mutate(fixture)
			}
			writeGuardFile(t, filepath.Join(fixture.root, "tofuops.yaml"), tc.config)
			cfg, err := config.Load(filepath.Join(fixture.root, "tofuops.yaml"))
			if err != nil {
				t.Fatalf("config.Load: %v", err)
			}
			fixture.cfg = cfg
			environ := []string{"TOFU_TFVARS_FILE=" + fixture.tfvars("dev")}

			_, resolveErr := Resolve(context.Background(), fixture.input("dev", environ))

			wantGuardExit(t, resolveErr, exitcode.Usage)
			wantText(t, resolveErr.Error(), tc.want...)
		})
	}
}

func TestResolveRejectsForbiddenPassthroughFlags(t *testing.T) {
	forbidden := []string{
		"-auto-approve",
		"-var-file=tf/envs/prod.tfvars",
		"-var=stack=prod",
		"-backend-config=prod.tfbackend",
		"-upgrade",
		"-reconfigure",
		"-migrate-state",
	}
	for _, flag := range forbidden {
		t.Run(flag, func(t *testing.T) {
			fixture := newGuardFixture(t)
			environ := []string{"TOFU_TFVARS_FILE=" + fixture.tfvars("dev")}

			_, err := Resolve(context.Background(), fixture.input("dev", environ, flag))

			wantGuardExit(t, err, exitcode.Usage)
			name, _, _ := strings.Cut(flag, "=")
			wantText(t, err.Error(), name)
		})
	}
}

func TestResolveAcceptsAllowedPassthroughFlagsAndWarnsOnTarget(t *testing.T) {
	fixture := newGuardFixture(t)
	environ := []string{"TOFU_TFVARS_FILE=" + fixture.tfvars("dev")}
	var stderr bytes.Buffer
	input := fixture.input("dev", environ, "-target=aws_instance.web", "-refresh=false")
	input.Stderr = &stderr

	spec, err := Resolve(context.Background(), input)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if strings.TrimSpace(stderr.String()) != "WARNING: -target narrows the plan" {
		t.Errorf("stderr = %q, want the -target warning", stderr.String())
	}
	want := []string{"-target=aws_instance.web", "-refresh=false"}
	if len(spec.Passthrough) != len(want) {
		t.Fatalf("Passthrough = %v, want %v", spec.Passthrough, want)
	}
	for index, arg := range want {
		if spec.Passthrough[index] != arg {
			t.Errorf("Passthrough[%d] = %q, want %q", index, spec.Passthrough[index], arg)
		}
	}
}

func TestResolveDoesNotWarnWithoutTarget(t *testing.T) {
	fixture := newGuardFixture(t)
	environ := []string{"TOFU_TFVARS_FILE=" + fixture.tfvars("dev")}
	var stderr bytes.Buffer
	input := fixture.input("dev", environ, "-refresh=false")
	input.Stderr = &stderr

	if _, err := Resolve(context.Background(), input); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want no warning without -target", stderr.String())
	}
}

func TestResolveResolvesARelativeTfvarsPathFromTheWorkingDirectory(t *testing.T) {
	fixture := newGuardFixture(t)
	t.Chdir(fixture.root)
	environ := []string{"TOFU_TFVARS_FILE=" + filepath.Join("tf", "envs", "dev.tfvars")}

	spec, err := Resolve(context.Background(), fixture.input("dev", environ))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if spec.TfvarsPath != fixture.tfvars("dev") {
		t.Errorf("TfvarsPath = %q, want %q", spec.TfvarsPath, fixture.tfvars("dev"))
	}
}
