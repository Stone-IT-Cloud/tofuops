package check

import (
	"slices"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
)

// bootstrapFindingCase is one row of the IAM-001 table: the fake IAM decisions
// and the finding the check must produce.
type bootstrapFindingCase struct {
	name       string
	denied     []string
	injectErr  error
	wantSev    string
	wantObs    string
	wantFixAll []string
}

func TestIAM001BootstrapPermissionFindings(t *testing.T) {
	cases := []bootstrapFindingCase{
		{name: "all allowed", wantSev: ""},
		{
			name:       "two actions denied",
			denied:     []string{"s3:CreateBucket", "iam:CreateRole"},
			wantSev:    SeverityFail,
			wantObs:    "iam:CreateRole, s3:CreateBucket",
			wantFixAll: []string{"iam:CreateRole", "s3:CreateBucket", "docs/user/security.md#bootstrap-permissions"},
		},
		{
			name:       "simulation not permitted",
			injectErr:  awsapi.ErrAccessDenied,
			wantSev:    SeverityWarn,
			wantObs:    "simulation not permitted",
			wantFixAll: []string{"iam:SimulatePrincipalPolicy", "docs/user/security.md#bootstrap-permissions"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newConvergedFixture(t)
			fixture.ports.iam.DenyActions(tc.denied...)
			if tc.injectErr != nil {
				fixture.ports.iam.SetError("SimulatePrincipalPolicy", tc.injectErr)
			}
			fixture.ports.reset()

			finding := runCheck(t, "IAM-001", &fixture.env)
			assertBootstrapFinding(t, fixture, finding, tc)
		})
	}
}

// assertBootstrapFinding checks the finding shape and dispatches to the small
// helpers that pin the read-only recorder and the remediation text.
func assertBootstrapFinding(t *testing.T, fixture *checkFixture, finding *Finding, tc bootstrapFindingCase) {
	t.Helper()
	assertBootstrapReadOnly(t, fixture)
	if tc.wantSev == "" {
		if finding != nil {
			t.Errorf("IAM-001 = %+v, want no finding", *finding)
		}
		return
	}
	if finding == nil {
		t.Fatalf("IAM-001 = nil, want a %s finding", tc.wantSev)
	}
	assertBootstrapFields(t, finding, tc)
}

// assertBootstrapReadOnly proves the check read STS and the simulation only.
func assertBootstrapReadOnly(t *testing.T, fixture *checkFixture) {
	t.Helper()
	if calls := fixture.ports.mutatingCalls(); len(calls) != 0 {
		t.Errorf("IAM-001 issued mutating calls %v, want none", calls)
	}
	if !slices.Contains(fixture.ports.sts.Calls, "CallerIdentity") {
		t.Errorf("STS calls = %v, want CallerIdentity", fixture.ports.sts.Calls)
	}
	wantSimulation := "SimulatePrincipalPolicy " + testHolder
	if !slices.Contains(fixture.ports.iam.Calls, wantSimulation) {
		t.Errorf("IAM calls = %v, want %q", fixture.ports.iam.Calls, wantSimulation)
	}
}

// assertBootstrapFields checks severity, observed, expected and remediation.
func assertBootstrapFields(t *testing.T, finding *Finding, tc bootstrapFindingCase) {
	t.Helper()
	if finding.ID != "IAM-001" || finding.Severity != tc.wantSev {
		t.Errorf("finding = %+v, want ID IAM-001 severity %s", *finding, tc.wantSev)
	}
	if finding.Resource == "" || finding.Expected == "" || finding.Remediation == "" {
		t.Errorf("finding has an empty field: %+v", *finding)
	}
	if finding.Observed != tc.wantObs {
		t.Errorf("Observed = %q, want %q", finding.Observed, tc.wantObs)
	}
	if !strings.Contains(finding.Expected, "bootstrap") {
		t.Errorf("Expected = %q, want the required action set summary", finding.Expected)
	}
	for _, want := range tc.wantFixAll {
		if !strings.Contains(finding.Remediation, want) {
			t.Errorf("Remediation = %q, want it to mention %q", finding.Remediation, want)
		}
	}
}

func TestIAM001SecretStoreSelectsOnlyItsReadActions(t *testing.T) {
	denied := []string{"ssm:GetParameter", "secretsmanager:GetSecretValue", "secretsmanager:DescribeSecret"}
	cases := []struct {
		name     string
		storeDoc string
		wantObs  string
		wantFind bool
	}{
		{name: "none omits ssm and sm", storeDoc: ""},
		{name: "github omits aws stores", storeDoc: "secrets:\n  kind: github\n"},
		{
			name:     "ssm includes only ssm read",
			storeDoc: "secrets:\n  kind: ssm\n  prefix: linia/tf\n",
			wantObs:  "ssm:GetParameter",
			wantFind: true,
		},
		{
			name:     "sm includes only secrets manager read",
			storeDoc: "secrets:\n  kind: sm\n  prefix: linia/tf\n",
			wantObs:  "secretsmanager:DescribeSecret, secretsmanager:GetSecretValue",
			wantFind: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := loadCheckConfig(t, baseConfigDoc(tc.storeDoc))
			fixture := newConvergedFixtureWith(t, writeBaseRepo(t), cfg)
			fixture.ports.iam.DenyActions(denied...)
			fixture.ports.reset()

			finding := runCheck(t, "IAM-001", &fixture.env)
			if !tc.wantFind {
				if finding != nil {
					t.Errorf("IAM-001 = %+v, want no finding", *finding)
				}
				return
			}
			if finding == nil {
				t.Fatal("IAM-001 = nil, want a FAIL finding")
			}
			if finding.Severity != SeverityFail || finding.Observed != tc.wantObs {
				t.Errorf("finding = %+v, want FAIL observed %q", *finding, tc.wantObs)
			}
		})
	}
}

func TestIAM001LockModeSelectsDynamoDBActions(t *testing.T) {
	denied := []string{"dynamodb:DescribeTable"}
	s3Cfg := loadCheckConfig(t, baseConfigDoc(""))
	s3Fixture := newConvergedFixtureWith(t, writeBaseRepo(t), s3Cfg)
	s3Fixture.ports.iam.DenyActions(denied...)
	s3Fixture.ports.reset()
	if finding := runCheck(t, "IAM-001", &s3Fixture.env); finding != nil {
		t.Errorf("lock.mode s3 IAM-001 = %+v, want no finding for a DynamoDB action", *finding)
	}

	dynamoCfg := loadCheckConfig(t, baseConfigDoc("lock:\n  mode: dynamodb\n  dynamodb_table: linia-locks\n"))
	dynamoFixture := newConvergedFixtureWith(t, writeBaseRepo(t), dynamoCfg)
	dynamoFixture.ports.iam.DenyActions(denied...)
	dynamoFixture.ports.reset()
	finding := runCheck(t, "IAM-001", &dynamoFixture.env)
	if finding == nil || finding.Severity != SeverityFail || finding.Observed != "dynamodb:DescribeTable" {
		t.Errorf("lock.mode dynamodb IAM-001 = %+v, want FAIL observed dynamodb:DescribeTable", finding)
	}
}
