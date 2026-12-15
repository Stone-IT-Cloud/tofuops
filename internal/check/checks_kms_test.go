package check

import (
	"context"
	"fmt"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
)

func baselineKeyID(t *testing.T, fixture *checkFixture) string {
	t.Helper()
	keyID, err := fixture.ports.kms.GetAlias(context.Background(), fixture.cfg.KMSAliasARN("dev"))
	if err != nil {
		t.Fatalf("GetAlias: %v", err)
	}
	fixture.ports.reset()
	return keyID
}

func TestKMChecksPassOnAConvergedBackend(t *testing.T) {
	fixture := newConvergedFixture(t)
	for _, id := range []string{"KM-001", "KM-002", "KM-003", "KM-004"} {
		assertCheckPass(t, id, &fixture.env)
	}
}

func TestKM001KeyDisabled(t *testing.T) {
	fixture := newConvergedFixture(t)
	keyID := baselineKeyID(t, fixture)
	meta, err := fixture.ports.kms.DescribeKey(context.Background(), keyID)
	if err != nil {
		t.Fatalf("DescribeKey: %v", err)
	}
	meta.Enabled = false
	meta.KeyState = "Disabled"
	fixture.ports.kms.SeedKey(meta)
	fixture.ports.reset()

	assertCheckFail(t, "KM-001", &fixture.env, SeverityFail)
}

func TestKM002RotationDisabled(t *testing.T) {
	fixture := newConvergedFixture(t)
	keyID := baselineKeyID(t, fixture)
	fixture.ports.kms.SeedKeyRotation(keyID, false)

	finding := assertCheckFail(t, "KM-002", &fixture.env, SeverityFail)
	if !contains(finding.Observed, "disabled") {
		t.Errorf("KM-002 observed = %q, want rotation disabled", finding.Observed)
	}
}

func TestKM003AliasPointsAtAnotherKey(t *testing.T) {
	fixture := newConvergedFixture(t)
	fixture.ports.kms.SeedKey(awsapi.KeyMetadata{
		KeyID:       "key-other",
		ARN:         fmt.Sprintf("arn:aws:kms:%s:%s:key/key-other", testRegion, testAccount),
		Description: "another key",
		Spec:        awsapi.KeySpecSymmetricDefault,
		Enabled:     true,
		KeyState:    "Enabled",
	})
	fixture.ports.kms.SeedAlias(fixture.cfg.KMSAliasARN("dev"), "key-other")

	assertCheckFail(t, "KM-003", &fixture.env, SeverityFail)
}

func TestKM004KeyPolicyWithoutDeployRole(t *testing.T) {
	fixture := newConvergedFixture(t)
	keyID := baselineKeyID(t, fixture)
	if err := fixture.ports.kms.PutKeyPolicy(context.Background(), keyID, "default", `{"Version":"2012-10-17","Statement":[]}`); err != nil {
		t.Fatalf("PutKeyPolicy: %v", err)
	}
	fixture.ports.reset()

	assertCheckFail(t, "KM-004", &fixture.env, SeverityWarn)
}
