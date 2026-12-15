package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func repoFixture(t *testing.T, mutate func(root string)) *checkFixture {
	t.Helper()
	withWritableAudit(t)
	root := writeBaseRepo(t)
	if mutate != nil {
		mutate(root)
	}
	cfg := loadCheckConfig(t, baseConfigDoc(""))
	repo, err := hclrepoLoad(root, cfg)
	if err != nil {
		t.Fatalf("load repo: %v", err)
	}
	ports := newFakePorts()
	env := Env{Cfg: cfg, Ports: ports, Repo: repo, RepoRoot: root, Env: "dev", TofuVersion: testTofuVersion}
	return &checkFixture{root: root, cfg: cfg, ports: ports, repo: repo, env: env}
}

func TestRepoChecksPassOnAConvergedRepository(t *testing.T) {
	fixture := repoFixture(t, nil)
	for _, id := range []string{
		"REPO-001", "REPO-002", "REPO-003", "REPO-004", "REPO-005",
		"REPO-006", "REPO-007", "REPO-008", "REPO-009",
	} {
		assertCheckPass(t, id, &fixture.env)
	}
}

func TestREPO001BackendDiffers(t *testing.T) {
	fixture := repoFixture(t, func(root string) {
		main := strings.Replace(baseMainTF, "use_lockfile         = true", "use_lockfile         = false", 1)
		mustWrite(t, filepath.Join(root, "tf", "main.tf"), main)
	})

	assertCheckFail(t, "REPO-001", &fixture.env, SeverityFail)
}

func TestREPO002RequiredVersionUnsatisfied(t *testing.T) {
	fixture := repoFixture(t, nil)
	fixture.env.TofuVersion = "1.12.0"

	assertCheckFail(t, "REPO-002", &fixture.env, SeverityFail)
}

// repoFixtureWithTFDir builds a check fixture whose configuration uses tfDir
// and whose lock file lives in that directory.
func repoFixtureWithTFDir(t *testing.T, tfDir, lockHost string) *checkFixture {
	t.Helper()
	withWritableAudit(t)
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, tfDir, "main.tf"), baseMainTF)
	mustWrite(t, filepath.Join(root, tfDir, "variables.tf"), baseVariablesTF)
	mustWrite(t, filepath.Join(root, tfDir, "envs", "dev.tfvars"), "stack = \"dev\"\n")
	mustWrite(t, filepath.Join(root, ".gitignore"), "*.tfstate\n*.tfplan\n*.auto.tfvars\n")
	if lockHost != "" {
		mustWrite(t, filepath.Join(root, tfDir, ".terraform.lock.hcl"),
			"provider \""+lockHost+"/hashicorp/aws\" {\n  version = \"5.100.0\"\n}\n")
	}
	cfg := loadCheckConfig(t, baseConfigDoc("repo:\n  tf_dir: \""+tfDir+"\"\n"))
	repo, err := hclrepoLoad(root, cfg)
	if err != nil {
		t.Fatalf("load repo: %v", err)
	}
	ports := newFakePorts()
	env := Env{Cfg: cfg, Ports: ports, Repo: repo, RepoRoot: root, Env: "dev", TofuVersion: testTofuVersion}
	return &checkFixture{root: root, cfg: cfg, ports: ports, repo: repo, env: env}
}

func TestREPO003ProviderHashesMissing(t *testing.T) {
	fixture := repoFixtureWithTFDir(t, "tf", "registry.terraform.io")

	assertCheckFail(t, "REPO-003", &fixture.env, SeverityWarn)
}

func TestREPO003AcceptsALockFileInTFDir(t *testing.T) {
	for _, tfDir := range []string{".", "tf"} {
		t.Run(tfDir, func(t *testing.T) {
			fixture := repoFixtureWithTFDir(t, tfDir, "registry.opentofu.org")
			assertCheckPass(t, "REPO-003", &fixture.env)
		})
	}
}

func TestREPO003WarnsWhenTheTFDirLockFileIsMissingOrHasOnlyTerraformHosts(t *testing.T) {
	for _, tfDir := range []string{".", "tf"} {
		t.Run(tfDir+"/missing", func(t *testing.T) {
			fixture := repoFixtureWithTFDir(t, tfDir, "")
			assertCheckFail(t, "REPO-003", &fixture.env, SeverityWarn)
		})
		t.Run(tfDir+"/terraform-only", func(t *testing.T) {
			fixture := repoFixtureWithTFDir(t, tfDir, "registry.terraform.io")
			finding := assertCheckFail(t, "REPO-003", &fixture.env, SeverityWarn)
			if !contains(finding.Observed, "registry.terraform.io") {
				t.Errorf("REPO-003 observed = %q, want the terraform host named", finding.Observed)
			}
		})
	}
}

func TestREPO004GitignoreIncomplete(t *testing.T) {
	fixture := repoFixture(t, func(root string) {
		mustWrite(t, filepath.Join(root, ".gitignore"), "*.tfstate\n*.auto.tfvars\n")
	})

	finding := assertCheckFail(t, "REPO-004", &fixture.env, SeverityWarn)
	if !contains(finding.Observed, "*.tfplan") {
		t.Errorf("REPO-004 observed = %q, want *.tfplan named", finding.Observed)
	}
}

func TestREPO004AcceptsGitignorePatternsScopedToTFDir(t *testing.T) {
	cases := []struct {
		name     string
		patterns string
	}{
		{name: "all scoped", patterns: "tf/*.tfstate\ntf/*.tfplan\ntf/*.auto.tfvars\n"},
		{name: "mixed", patterns: "*.tfstate\n*.tfplan\ntf/*.auto.tfvars\ntf/*.auto.tfvars.json\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := repoFixture(t, func(root string) {
				mustWrite(t, filepath.Join(root, ".gitignore"), tc.patterns)
			})
			assertCheckPass(t, "REPO-004", &fixture.env)
		})
	}
}

func TestREPO004AcceptsLiteralPatternsWhenTFDirIsRoot(t *testing.T) {
	fixture := repoFixtureWithTFDir(t, ".", "registry.opentofu.org")

	assertCheckPass(t, "REPO-004", &fixture.env)
}

func TestREPO005TfvarsMissingOrWrongStack(t *testing.T) {
	missing := repoFixture(t, func(root string) {
		if err := os.Remove(filepath.Join(root, "tf", "envs", "dev.tfvars")); err != nil {
			t.Fatalf("remove tfvars: %v", err)
		}
	})
	assertCheckFail(t, "REPO-005", &missing.env, SeverityFail)

	wrongStack := repoFixture(t, func(root string) {
		mustWrite(t, filepath.Join(root, "tf", "envs", "dev.tfvars"), "stack = \"prod\"\n")
	})
	finding := assertCheckFail(t, "REPO-005", &wrongStack.env, SeverityFail)
	if !contains(finding.Observed, "prod") {
		t.Errorf("REPO-005 observed = %q, want the wrong stack named", finding.Observed)
	}
}

func TestREPO006TofuMissingOrOld(t *testing.T) {
	missing := repoFixture(t, nil)
	missing.env.TofuVersion = ""
	assertCheckFail(t, "REPO-006", &missing.env, SeverityFail)

	old := repoFixture(t, nil)
	old.env.TofuVersion = "1.12.0"
	assertCheckFail(t, "REPO-006", &old.env, SeverityFail)
}

func TestREPO007StalePlanFile(t *testing.T) {
	fixture := repoFixture(t, func(root string) {
		plan := filepath.Join(root, ".tofuops", "plans", "tfplan.dev.1")
		mustWrite(t, plan, "{}")
		old := time.Now().Add(-25 * time.Hour)
		if err := os.Chtimes(plan, old, old); err != nil {
			t.Fatalf("chtimes: %v", err)
		}
	})

	finding := assertCheckFail(t, "REPO-007", &fixture.env, SeverityWarn)
	if !contains(finding.Observed, "tfplan.dev.1") {
		t.Errorf("REPO-007 observed = %q, want the stale plan named", finding.Observed)
	}
}

func TestREPO008PreCommitConfigMissing(t *testing.T) {
	fixture := repoFixture(t, func(root string) {
		if err := os.Remove(filepath.Join(root, ".pre-commit-config.yaml")); err != nil {
			t.Fatalf("remove pre-commit config: %v", err)
		}
	})

	finding := assertCheckFail(t, "REPO-008", &fixture.env, SeverityWarn)
	if finding.Remediation != "tofuops precommit install --repo ." {
		t.Errorf("REPO-008 remediation = %q, want the install command", finding.Remediation)
	}
	if !contains(finding.Observed, "missing") {
		t.Errorf("REPO-008 observed = %q, want the missing file named", finding.Observed)
	}
	if contains(finding.Observed, "#13") || contains(finding.Expected, "#13") {
		t.Errorf("REPO-008 still carries the placeholder: %+v", *finding)
	}
}

func TestREPO008PreCommitConfigDrifted(t *testing.T) {
	fixture := repoFixture(t, func(root string) {
		target := filepath.Join(root, ".pre-commit-config.yaml")
		content, err := os.ReadFile(target) //nolint:gosec // test reads its own fixture file.
		if err != nil {
			t.Fatalf("read pre-commit config: %v", err)
		}
		drifted := strings.Replace(string(content), "      - id: detect-private-key\n", "", 1)
		mustWrite(t, target, drifted)
	})

	finding := assertCheckFail(t, "REPO-008", &fixture.env, SeverityWarn)
	if finding.Remediation != "tofuops precommit install --repo ." {
		t.Errorf("REPO-008 remediation = %q, want the install command", finding.Remediation)
	}
	if !contains(finding.Observed, "detect-private-key") {
		t.Errorf("REPO-008 observed = %q, want the missing hook named", finding.Observed)
	}
}

func TestREPO009EncryptionBlockMissing(t *testing.T) {
	fixture := repoFixture(t, func(root string) {
		mustWrite(t, filepath.Join(root, "tf", "main.tf"),
			"terraform {\n  required_version = \">= 1.13.0\"\n}\n")
	})

	assertCheckFail(t, "REPO-009", &fixture.env, SeverityWarn)
}
