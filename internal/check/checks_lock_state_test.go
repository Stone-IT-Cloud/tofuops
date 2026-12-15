package check

import (
	"testing"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
)

func dynamoConfig(t *testing.T) *checkFixture {
	t.Helper()
	withWritableAudit(t)
	root := writeBaseRepo(t)
	cfg := loadCheckConfig(t, baseConfigDoc("lock:\n  mode: dynamodb\n  dynamodb_table: linia-state-locks\n"))
	ports := newFakePorts()
	repo, err := hclrepoLoad(root, cfg)
	if err != nil {
		t.Fatalf("load repo: %v", err)
	}
	env := Env{Cfg: cfg, Ports: ports, Repo: repo, RepoRoot: root, Env: "dev", TofuVersion: testTofuVersion}
	return &checkFixture{root: root, cfg: cfg, ports: ports, repo: repo, env: env}
}

func TestLK001DynamoLockConflict(t *testing.T) {
	fixture := newConvergedFixture(t)
	assertCheckPass(t, "LK-001", &fixture.env)

	doc := baseConfigDoc("lock:\n  mode: dynamodb\n  dynamodb_table: linia-state-locks\n")
	env := fixture.env
	env.Cfg = loadCheckConfig(t, doc)
	assertCheckFail(t, "LK-001", &env, SeverityFail)
}

func TestLK002DynamoTable(t *testing.T) {
	passFixture := dynamoConfig(t)
	passFixture.ports.dynamo.SeedTable(awsapi.Table{
		Name: "linia-state-locks", Status: "ACTIVE", PITREnabled: true, DeletionProtection: true,
	})
	assertCheckPass(t, "LK-002", &passFixture.env)

	failFixture := dynamoConfig(t)
	failFixture.ports.dynamo.SeedTable(awsapi.Table{
		Name: "linia-state-locks", Status: "ACTIVE", PITREnabled: false, DeletionProtection: true,
	})
	assertCheckFail(t, "LK-002", &failFixture.env, SeverityFail)
}

func TestLK003StaleLock(t *testing.T) {
	fixture := newConvergedFixture(t)
	assertCheckPass(t, "LK-003", &fixture.env)

	since := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	fixture.ports.bucket.SeedObject(testBucket, testDevLockKey,
		[]byte(`{"holder":"alice","since":"`+since+`"}`))
	finding := assertCheckFail(t, "LK-003", &fixture.env, SeverityFail)
	if !contains(finding.Observed, testDevLockKey) && !contains(finding.Resource, testDevLockKey) {
		t.Errorf("LK-003 finding = %+v, want it to name %s", *finding, testDevLockKey)
	}
}

func TestStateChecksPassOnAConvergedBackend(t *testing.T) {
	fixture := newConvergedFixture(t)
	for _, id := range []string{"ST-001", "ST-002", "ST-003", "ST-004"} {
		assertCheckPass(t, id, &fixture.env)
	}
}

func TestST001StateMissing(t *testing.T) {
	fixture := newBareFixture(t)
	assertCheckFail(t, "ST-001", &fixture.env, SeverityFail)
}

func TestST002StateEmpty(t *testing.T) {
	fixture := newConvergedFixture(t)
	fixture.ports.bucket.SeedObject(testBucket, testStateKey, []byte{})

	assertCheckFail(t, "ST-002", &fixture.env, SeverityFail)
}

func TestST003PlaintextStateWarning(t *testing.T) {
	fixture := newConvergedFixture(t)
	fixture.ports.bucket.SeedObject(testBucket, testStateKey, []byte(`{"version":4}`))

	assertCheckFail(t, "ST-003", &fixture.env, SeverityWarn)
}

func TestST004SingleVersionWarning(t *testing.T) {
	fixture := newBareFixture(t)
	fixture.ports.bucket.SeedObject(testBucket, testStateKey, []byte("only-one-version"))

	assertCheckFail(t, "ST-004", &fixture.env, SeverityWarn)
}
