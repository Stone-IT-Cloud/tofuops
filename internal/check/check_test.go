package check

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

func TestRunRejectsAnUnconfiguredOnlyEnv(t *testing.T) {
	fixture := newConvergedFixture(t)
	_, err := Run(context.Background(), fixture.env, Options{OnlyEnv: "staging"})
	var coded *exitcode.Error
	if !errors.As(err, &coded) || coded.Code != exitcode.Usage {
		t.Fatalf("Run error = %v, want a usage error (exit 2)", err)
	}
}

func TestRunSortsFindingsAndReportsSummary(t *testing.T) {
	fixture := newBareFixture(t)
	report, err := Run(context.Background(), fixture.env, Options{RepoPath: fixture.root})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if report.Project != testProject || report.Account != testAccount || report.Region != testRegion {
		t.Errorf("report identity = %+v, want project/account/region", report)
	}
	if len(report.Findings) == 0 {
		t.Fatal("report has no findings against an empty backend, want failures")
	}
	assertFindingsSorted(t, report.Findings)
	assertSummaryMatches(t, report.Findings, report.Summary)
}

func assertFindingsSorted(t *testing.T, findings []Finding) {
	t.Helper()
	for index := 1; index < len(findings); index++ {
		previous, current := findings[index-1], findings[index]
		if previous.ID > current.ID || (previous.ID == current.ID && previous.Resource > current.Resource) {
			t.Errorf("findings are not sorted by ID then Resource at %d: %+v then %+v", index, previous, current)
		}
	}
}

func assertSummaryMatches(t *testing.T, findings []Finding, summary map[string]int) {
	t.Helper()
	counts := map[string]int{"fail": 0, "warn": 0, "info": 0}
	for _, finding := range findings {
		switch finding.Severity {
		case SeverityFail:
			counts["fail"]++
		case SeverityWarn:
			counts["warn"]++
		case SeverityInfo:
			counts["info"]++
		}
	}
	for _, key := range []string{"fail", "warn", "info"} {
		if summary[key] != counts[key] {
			t.Errorf("summary[%q] = %d, want %d", key, summary[key], counts[key])
		}
	}
}

func TestRunWithoutRepoPathEmitsTheSkippedMarker(t *testing.T) {
	fixture := newConvergedFixture(t)
	report, err := Run(context.Background(), fixture.env, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	found := false
	for _, finding := range report.Findings {
		if finding.ID == "REPO-000" {
			found = true
			if finding.Severity != SeverityInfo || !strings.Contains(finding.Observed, "repo checks skipped (no --repo)") {
				t.Errorf("REPO-000 finding = %+v, want the INFO skipped marker", finding)
			}
		}
		if strings.HasPrefix(finding.ID, "REPO-") && finding.ID != "REPO-000" {
			t.Errorf("REPO checks ran without --repo: %+v", finding)
		}
		if strings.HasPrefix(finding.ID, "SEC-") {
			t.Errorf("SEC checks ran without --secrets: %+v", finding)
		}
	}
	if !found {
		t.Error("no REPO-000 finding without --repo")
	}
}

func TestRunIsReadOnlyAgainstADriftedFake(t *testing.T) {
	fixture := ssmFixture(t, `{"SENTRY_DSN":"`+checkSentinel+`"}`)
	fixture.ports.bucket.SeedVersioning(testBucket, awsapi.VersioningSuspended)
	fixture.ports.bucket.SeedEncryption(testBucket, awsapi.Encryption{Algorithm: awsapi.EncryptionAES256, BucketKeyEnabled: false})
	fixture.ports.bucket.SeedPolicy(testBucket, "{ not json")
	fixture.ports.kms.SeedKeyRotation(baselineKeyID(t, fixture), false)
	fixture.ports.ssm.SetError("GetParameter", awsapi.ErrAccessDenied)
	fixture.ports.reset()

	report, err := Run(context.Background(), fixture.env, Options{Secrets: true, RepoPath: fixture.root})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(report.Findings) == 0 {
		t.Fatal("drifted run produced no findings")
	}
	if calls := fixture.ports.mutatingCalls(); len(calls) != 0 {
		t.Errorf("check issued mutating calls %v, want none", calls)
	}
}

func TestRunScopesEnvChecksToOnlyEnv(t *testing.T) {
	fixture := newTwoEnvFixture(t)
	keyID, err := fixture.ports.kms.GetAlias(context.Background(), fixture.cfg.KMSAliasARN("prod"))
	if err != nil {
		t.Fatalf("GetAlias: %v", err)
	}
	fixture.ports.kms.SeedKeyRotation(keyID, false)
	fixture.ports.reset()

	scoped, err := Run(context.Background(), fixture.env, Options{OnlyEnv: "dev"})
	if err != nil {
		t.Fatalf("Run dev: %v", err)
	}
	for _, finding := range scoped.Findings {
		if strings.Contains(finding.Resource, "prod") || strings.Contains(finding.Observed, "prod") {
			t.Errorf("--env dev produced a prod finding: %+v", finding)
		}
		if finding.Severity == SeverityFail {
			t.Errorf("--env dev found a failure on the converged dev env: %+v", finding)
		}
	}

	all, err := Run(context.Background(), fixture.env, Options{})
	if err != nil {
		t.Fatalf("Run all: %v", err)
	}
	foundProd := false
	for _, finding := range all.Findings {
		if finding.ID == "KM-002" && strings.Contains(finding.Resource, "prod") {
			foundProd = true
		}
	}
	if !foundProd {
		t.Error("Run without --env did not report the prod KM-002 finding")
	}
}

func newTwoEnvFixture(t *testing.T) *checkFixture {
	t.Helper()
	withWritableAudit(t)
	root := writeBaseRepo(t)
	doc := `schema_version: 1
project: ` + testProject + `
account_id: "` + testAccount + `"
region: ` + testRegion + `
state:
  prefix: tofuops
envs: [dev, prod]
github:
  org: Stone-IT-Cloud
  repo: linia
`
	cfg := loadCheckConfig(t, doc)
	return newConvergedFixtureWith(t, root, cfg)
}
