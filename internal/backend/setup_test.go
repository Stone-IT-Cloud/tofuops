package backend

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
)

const (
	testBucket  = "linia-tfstate-454334563305"
	testRegion  = "us-east-1"
	testAccount = "454334563305"
	testHolder  = "arn:aws:iam::454334563305:role/tofuops-setup"
	lockObject  = "tofuops/setup.lock"
)

// setupConfig loads a valid configuration for the fixtures. sse overrides
// state.sse when it is not empty.
func setupConfig(t *testing.T, sse string) *config.Config {
	t.Helper()
	if sse == "" {
		sse = awsapi.EncryptionAES256
	}
	doc := `schema_version: 1
project: linia
account_id: "` + testAccount + `"
region: ` + testRegion + `
state:
  prefix: tofuops
  sse: ` + sse + `
envs: [dev]
github:
  org: Stone-IT-Cloud
  repo: linia
`
	cfg, err := config.LoadBytes([]byte(doc), "tofuops.yaml")
	if err != nil {
		t.Fatalf("LoadBytes: %v", err)
	}
	return cfg
}

// setupFixtures keeps the identity fakes of each test bucket, so a repeated
// run over the same bucket sees the resources the first run created.
var setupFixtures = map[*fakes.FakeBucket]*identityFixture{}

// runSetup reconciles with the given fake bucket and the identity fakes bound
// to it.
func runSetup(t *testing.T, cfg *config.Config, opts Options, bucket *fakes.FakeBucket) ([]Action, error) {
	t.Helper()
	fixture := setupFixtures[bucket]
	if fixture == nil {
		fixture = newIdentityFixture()
		fixture.bucket = bucket
		fixture.ports.Bucket = bucket
		setupFixtures[bucket] = fixture
	}
	if opts.Holder == "" {
		opts.Holder = testHolder
	}
	return Run(context.Background(), cfg, opts, fixture.ports)
}

// actionIDs returns the recorded step IDs in order.
func actionIDs(actions []Action) []string {
	ids := make([]string, 0, len(actions))
	for _, action := range actions {
		ids = append(ids, action.ID)
	}
	return ids
}

// actionNamed returns the recorded action of one step.
func actionNamed(t *testing.T, actions []Action, id string) Action {
	t.Helper()
	for _, action := range actions {
		if action.ID == id {
			return action
		}
	}
	t.Fatalf("no action recorded for step %q (recorded: %v)", id, actionIDs(actions))
	return Action{}
}

// bucketWrites returns the recorded mutating calls that are not the lock being
// taken and released: those two are the only writes a converged run makes.
func bucketWrites(bucket *fakes.FakeBucket) []string {
	var writes []string
	for _, call := range bucket.MutatingCalls() {
		if call == "PutObject "+testBucket+"/"+lockObject || call == "DeleteObject "+testBucket+"/"+lockObject {
			continue
		}
		writes = append(writes, call)
	}
	return writes
}

func countCalls(bucket *fakes.FakeBucket, want string) int {
	count := 0
	for _, call := range bucket.Calls {
		if call == want {
			count++
		}
	}
	return count
}

func TestSetupCreatesEveryBucketStepInOrder(t *testing.T) {
	cfg := setupConfig(t, "")
	bucket := &fakes.FakeBucket{}

	actions, err := runSetup(t, cfg, Options{}, bucket)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	wantIDs := identityActionIDs("dev")
	if got := actionIDs(actions); !slices.Equal(got, wantIDs) {
		t.Fatalf("step order = %v, want %v", got, wantIDs)
	}
	for index, action := range actions {
		if action.Action != ActionCreated {
			t.Errorf("step %s = %q, want %q", action.ID, action.Action, ActionCreated)
		}
		if index < 7 {
			if want := "s3://" + testBucket; action.Resource != want {
				t.Errorf("step %s resource = %q, want %q", action.ID, action.Resource, want)
			}
		}
	}
	if got := countCalls(bucket, "DeleteObject "+testBucket+"/"+lockObject); got != 1 {
		t.Errorf("lock releases = %d, want 1", got)
	}
	assertBucketConverged(t, bucket)
}

// assertBucketConverged checks the stored state of the state bucket over the
// whole desired configuration.
func assertBucketConverged(t *testing.T, bucket *fakes.FakeBucket) {
	t.Helper()
	assertBucketHistory(t, bucket)
	assertBucketProtection(t, bucket)
	wantLifecycle := awsapi.LifecycleRules{AbortIncompleteMultipartUploadDays: 7, ExpireNoncurrentVersionDays: 90}
	if rules, err := bucket.GetLifecycle(context.Background(), testBucket); err != nil || rules != wantLifecycle {
		t.Errorf("lifecycle = %+v (err %v), want %+v", rules, err, wantLifecycle)
	}
	wantTags := map[string]string{"managed-by": "tofuops", "project": "linia", "component": "opentofu-state"}
	if tags, err := bucket.GetBucketTags(context.Background(), testBucket); err != nil || !maps.Equal(tags, wantTags) {
		t.Errorf("tags = %v (err %v), want %v", tags, err, wantTags)
	}
}

// assertBucketHistory checks the settings that keep every state version and its
// encryption intact.
func assertBucketHistory(t *testing.T, bucket *fakes.FakeBucket) {
	t.Helper()
	if status, err := bucket.GetVersioning(context.Background(), testBucket); err != nil || status != awsapi.VersioningEnabled {
		t.Errorf("versioning = %q (err %v), want Enabled", status, err)
	}
	want := awsapi.Encryption{Algorithm: awsapi.EncryptionAES256, BucketKeyEnabled: true}
	if encryption, err := bucket.GetEncryption(context.Background(), testBucket); err != nil || encryption != want {
		t.Errorf("encryption = %+v (err %v), want %+v", encryption, err, want)
	}
}

// assertBucketProtection checks the settings that keep the bucket private and
// the policy managed.
func assertBucketProtection(t *testing.T, bucket *fakes.FakeBucket) {
	t.Helper()
	if block, err := bucket.GetPublicAccessBlock(context.Background(), testBucket); err != nil || block != DesiredPublicAccessBlock() {
		t.Errorf("public access block = %+v (err %v), want all four flags true", block, err)
	}
	if controls, err := bucket.GetOwnershipControls(context.Background(), testBucket); err != nil || controls != DesiredOwnership() {
		t.Errorf("ownership = %+v (err %v), want %+v", controls, err, DesiredOwnership())
	}
	policy, err := bucket.GetBucketPolicy(context.Background(), testBucket)
	if err != nil {
		t.Errorf("policy: %v", err)
	} else if !strings.Contains(policy, `"Sid":"TofuopsDenyInsecureTransport"`) {
		t.Errorf("policy = %s, want the managed statement", policy)
	}
}

func TestSetupSecondRunChangesNothing(t *testing.T) {
	cfg := setupConfig(t, "")
	bucket := &fakes.FakeBucket{}
	if _, err := runSetup(t, cfg, Options{}, bucket); err != nil {
		t.Fatalf("first run: %v", err)
	}
	bucket.Reset()

	actions, err := runSetup(t, cfg, Options{}, bucket)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	for _, action := range actions {
		if action.Action != ActionUnchanged {
			t.Errorf("second run step %s = %q, want %q", action.ID, action.Action, ActionUnchanged)
		}
	}
	if writes := bucketWrites(bucket); len(writes) != 0 {
		t.Errorf("second run wrote %v, want nothing beyond the lock", writes)
	}
}

func TestSetupRepairsDriftedBucketSettings(t *testing.T) {
	cfg := setupConfig(t, "")
	bucket := &fakes.FakeBucket{}
	if _, err := runSetup(t, cfg, Options{}, bucket); err != nil {
		t.Fatalf("converge: %v", err)
	}
	bucket.SeedVersioning(testBucket, awsapi.VersioningSuspended)
	bucket.SeedPublicAccessBlock(testBucket, awsapi.PublicAccessBlock{BlockPublicACLs: true, BlockPublicPolicy: true, RestrictPublicBuckets: true})
	bucket.SeedPolicy(testBucket, `{"Version":"2012-10-17","Statement":[`+foreignStatement+`]}`)
	bucket.Reset()

	actions, err := runSetup(t, cfg, Options{}, bucket)
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	drifted := []string{"versioning", "public-access-block", "bucket-policy"}
	for _, action := range actions {
		want := ActionUnchanged
		if slices.Contains(drifted, action.ID) {
			want = ActionUpdated
		}
		if action.Action != want {
			t.Errorf("step %s = %q, want %q", action.ID, action.Action, want)
		}
	}
	assertBucketConverged(t, bucket)
	if writes := bucketWrites(bucket); len(writes) != 3 {
		t.Errorf("writes = %v, want exactly the three drifted settings", writes)
	}
}

func TestSetupKeepsForeignPolicyStatements(t *testing.T) {
	cfg := setupConfig(t, "")
	bucket := &fakes.FakeBucket{}
	bucket.SeedBucket(testBucket, testRegion)
	bucket.SeedVersioning(testBucket, awsapi.VersioningEnabled)
	bucket.SeedPolicy(testBucket, `{"Version":"2012-10-17","Statement":[`+foreignStatement+`,`+legacyStatement+`]}`)

	if _, err := runSetup(t, cfg, Options{}, bucket); err != nil {
		t.Fatalf("Run: %v", err)
	}

	policy, err := bucket.GetBucketPolicy(context.Background(), testBucket)
	if err != nil {
		t.Fatalf("GetBucketPolicy: %v", err)
	}
	want := `{"Version":"2012-10-17","Statement":[` + foreignStatement + `,` + wantManagedStatement + `]}`
	if policy != want {
		t.Errorf("policy = %s\nwant %s", policy, want)
	}
}

func TestSetupRefusesAnUnparsableBucketPolicy(t *testing.T) {
	cfg := setupConfig(t, "")
	bucket := &fakes.FakeBucket{}
	bucket.SeedBucket(testBucket, testRegion)
	bucket.SeedVersioning(testBucket, awsapi.VersioningEnabled)
	bucket.SeedPolicy(testBucket, "{ this is not json")

	_, err := runSetup(t, cfg, Options{}, bucket)

	wantUsageError(t, err, testBucket)
	if got := countCalls(bucket, "PutBucketPolicy "+testBucket); got != 0 {
		t.Errorf("PutBucketPolicy calls = %d, want 0: an unknown policy is never overwritten", got)
	}
	if got := countCalls(bucket, "DeleteObject "+testBucket+"/"+lockObject); got != 1 {
		t.Errorf("lock releases = %d, want 1", got)
	}
}

func TestSetupRefusesABucketInAnotherRegionBeforeAnyWrite(t *testing.T) {
	cfg := setupConfig(t, "")
	bucket := &fakes.FakeBucket{}
	bucket.SeedBucket(testBucket, "eu-west-1")

	_, err := runSetup(t, cfg, Options{}, bucket)

	wantUsageError(t, err, "eu-west-1")
	if !strings.Contains(err.Error(), testRegion) {
		t.Errorf("error = %q, want both regions named", err)
	}
	if !strings.Contains(err.Error(), "cannot be moved") {
		t.Errorf("error = %q, want it to say the bucket cannot be moved", err)
	}
	if writes := bucket.MutatingCalls(); len(writes) != 0 {
		t.Errorf("a region mismatch wrote %v, want nothing at all", writes)
	}
}

func TestSetupRefusesAGloballyTakenBucketName(t *testing.T) {
	cfg := setupConfig(t, "")
	bucket := &fakes.FakeBucket{}
	bucket.SetError("CreateBucket", awsapi.ErrAlreadyExists)

	_, err := runSetup(t, cfg, Options{}, bucket)

	wantUsageError(t, err, testBucket)
	if !strings.Contains(err.Error(), "state.bucket") {
		t.Errorf("error = %q, want it to point at state.bucket", err)
	}
	if writes := bucket.MutatingCalls(); !slices.Equal(writes, []string{"CreateBucket " + testBucket}) {
		t.Errorf("writes = %v, want only the refused CreateBucket", writes)
	}
}

func TestSetupDryRunReportsWouldCreateAndWritesNothing(t *testing.T) {
	cfg := setupConfig(t, "")
	bucket := &fakes.FakeBucket{}

	actions, err := runSetup(t, cfg, Options{DryRun: true}, bucket)
	if err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	if len(actions) != len(identityActionIDs("dev")) {
		t.Fatalf("actions = %v, want every step", actionIDs(actions))
	}
	for _, action := range actions {
		if action.Action != ActionWouldCreate {
			t.Errorf("dry-run step %s = %q, want %q", action.ID, action.Action, ActionWouldCreate)
		}
	}
	if writes := bucket.MutatingCalls(); len(writes) != 0 {
		t.Errorf("dry-run wrote %v, want nothing at all, not even the lock", writes)
	}
}

func TestSetupDryRunReportsWouldUpdateForDrift(t *testing.T) {
	cfg := setupConfig(t, "")
	bucket := &fakes.FakeBucket{}
	if _, err := runSetup(t, cfg, Options{}, bucket); err != nil {
		t.Fatalf("converge: %v", err)
	}
	bucket.SeedVersioning(testBucket, awsapi.VersioningSuspended)
	bucket.Reset()

	actions, err := runSetup(t, cfg, Options{DryRun: true}, bucket)
	if err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	if got := actionNamed(t, actions, "versioning").Action; got != ActionWouldUpdate {
		t.Errorf("versioning = %q, want %q", got, ActionWouldUpdate)
	}
	if got := actionNamed(t, actions, "tags").Action; got != ActionUnchanged {
		t.Errorf("tags = %q, want %q", got, ActionUnchanged)
	}
	if writes := bucket.MutatingCalls(); len(writes) != 0 {
		t.Errorf("dry-run wrote %v, want nothing", writes)
	}
}

func TestSetupDryRunOnAConvergedBucketReportsUnchanged(t *testing.T) {
	cfg := setupConfig(t, "")
	bucket := &fakes.FakeBucket{}
	if _, err := runSetup(t, cfg, Options{}, bucket); err != nil {
		t.Fatalf("converge: %v", err)
	}
	bucket.Reset()

	actions, err := runSetup(t, cfg, Options{DryRun: true}, bucket)
	if err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	for _, action := range actions {
		if action.Action != ActionUnchanged {
			t.Errorf("dry-run step %s = %q, want %q", action.ID, action.Action, ActionUnchanged)
		}
	}
	if writes := bucket.MutatingCalls(); len(writes) != 0 {
		t.Errorf("dry-run wrote %v, want nothing", writes)
	}
}

func TestSetupKeepsForeignTags(t *testing.T) {
	cfg := setupConfig(t, "")
	bucket := &fakes.FakeBucket{}
	bucket.SeedBucket(testBucket, testRegion)
	bucket.SeedVersioning(testBucket, awsapi.VersioningEnabled)
	bucket.SeedTags(testBucket, map[string]string{"owner": "team-a", "managed-by": "someone-else"})

	if _, err := runSetup(t, cfg, Options{}, bucket); err != nil {
		t.Fatalf("Run: %v", err)
	}

	tags, err := bucket.GetBucketTags(context.Background(), testBucket)
	if err != nil {
		t.Fatalf("GetBucketTags: %v", err)
	}
	want := map[string]string{
		"owner":      "team-a",
		"managed-by": "tofuops",
		"project":    "linia",
		"component":  "opentofu-state",
	}
	if !maps.Equal(tags, want) {
		t.Errorf("tags = %v, want %v", tags, want)
	}
}

func TestSetupUsesTheKMSKeyWhenSSEIsKMS(t *testing.T) {
	cfg := setupConfig(t, awsapi.EncryptionKMS)
	bucket := &fakes.FakeBucket{}

	actions, err := runSetup(t, cfg, Options{}, bucket)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := actionNamed(t, actions, "encryption").Action; got != ActionCreated {
		t.Errorf("encryption = %q, want %q", got, ActionCreated)
	}
	encryption, err := bucket.GetEncryption(context.Background(), testBucket)
	if err != nil {
		t.Fatalf("GetEncryption: %v", err)
	}
	want := awsapi.Encryption{Algorithm: awsapi.EncryptionKMS, KMSKeyID: cfg.KMSAliasResourceARN("dev"), BucketKeyEnabled: true}
	if encryption != want {
		t.Errorf("encryption = %+v, want %+v", encryption, want)
	}
}

func TestSetupFreshAccountWithKMSConvergesInOneRun(t *testing.T) {
	cfg := setupConfig(t, awsapi.EncryptionKMS)
	bucket := &fakes.FakeBucket{}

	actions, err := runSetup(t, cfg, Options{}, bucket)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := actionNamed(t, actions, "encryption").Action; got != ActionCreated {
		t.Errorf("encryption = %q, want %q", got, ActionCreated)
	}
	wantKey := cfg.KMSAliasResourceARN("dev")
	encryption, err := bucket.GetEncryption(context.Background(), testBucket)
	if err != nil {
		t.Fatalf("GetEncryption: %v", err)
	}
	if want := (awsapi.Encryption{Algorithm: awsapi.EncryptionKMS, KMSKeyID: wantKey, BucketKeyEnabled: true}); encryption != want {
		t.Errorf("encryption = %+v, want %+v", encryption, want)
	}
	fixture := setupFixtures[bucket]
	if _, aliasErr := fixture.kms.GetAlias(context.Background(), cfg.KMSAliasARN("dev")); aliasErr != nil {
		t.Errorf("KMS alias of dev = %v, want the created alias", aliasErr)
	}
	if steps := actionIDs(actions); slices.Index(steps, "kms:dev") > slices.Index(steps, "encryption") {
		t.Errorf("step order = %v, want kms before encryption", steps)
	}
	bucket.Reset()

	actions, err = runSetup(t, cfg, Options{}, bucket)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	for _, action := range actions {
		if action.Action != ActionUnchanged {
			t.Errorf("second run step %s = %q, want %q", action.ID, action.Action, ActionUnchanged)
		}
	}
}

func TestSetupRepairsABucketEncryptionPointingAtAGarbageKMSKey(t *testing.T) {
	cfg := setupConfig(t, awsapi.EncryptionKMS)
	bucket := &fakes.FakeBucket{}
	bucket.SeedBucket(testBucket, testRegion)
	bucket.SeedVersioning(testBucket, awsapi.VersioningEnabled)
	bucket.SeedEncryption(testBucket, awsapi.Encryption{
		Algorithm:        awsapi.EncryptionKMS,
		KMSKeyID:         "<set the state KMS key ARN from tofuops setup>",
		BucketKeyEnabled: true,
	})

	actions, err := runSetup(t, cfg, Options{}, bucket)

	if err != nil {
		t.Fatalf("Run over a garbage default encryption: %v", err)
	}
	if got := lastPutOptions(t, bucket, lockObject).ServerSideEncryption; got != awsapi.EncryptionAES256 {
		t.Errorf("lock ServerSideEncryption = %q, want %q", got, awsapi.EncryptionAES256)
	}
	if got := actionNamed(t, actions, "kms:dev").Action; got != ActionCreated {
		t.Errorf("kms:dev = %q, want %q", got, ActionCreated)
	}
	if got := actionNamed(t, actions, "encryption").Action; got != ActionUpdated {
		t.Errorf("encryption = %q, want %q", got, ActionUpdated)
	}
	wantKey := cfg.KMSAliasResourceARN("dev")
	encryption, err := bucket.GetEncryption(context.Background(), testBucket)
	if err != nil {
		t.Fatalf("GetEncryption: %v", err)
	}
	if want := (awsapi.Encryption{Algorithm: awsapi.EncryptionKMS, KMSKeyID: wantKey, BucketKeyEnabled: true}); encryption != want {
		t.Errorf("encryption = %+v, want %+v", encryption, want)
	}
}

func TestSetupRefusesAFreshLockAndRunsNoConfigurationStep(t *testing.T) {
	cfg := setupConfig(t, "")
	bucket := &fakes.FakeBucket{}
	bucket.SeedBucket(testBucket, testRegion)
	bucket.SeedObject(testBucket, lockObject, lockBodyAt(testHolder, time.Now().UTC().Add(-time.Minute)))

	_, err := runSetup(t, cfg, Options{}, bucket)

	wantUsageError(t, err, testHolder)
	for _, call := range bucket.Calls {
		switch call {
		case "HeadBucket " + testBucket,
			"GetBucketLocation " + testBucket,
			"GetVersioning " + testBucket,
			"PutVersioning " + testBucket,
			"PutObject " + testBucket + "/" + lockObject,
			"GetObject " + testBucket + "/" + lockObject:
		default:
			t.Errorf("held lock issued %q, want no configuration call beyond versioning", call)
		}
	}
}

func TestSetupReplacesAStaleLockAndReleasesIt(t *testing.T) {
	cfg := setupConfig(t, "")
	bucket := &fakes.FakeBucket{}
	bucket.SeedBucket(testBucket, testRegion)
	bucket.SeedObject(testBucket, lockObject, lockBodyAt("arn:aws:iam::454334563305:role/earlier", time.Now().UTC().Add(-time.Hour)))

	actions, err := runSetup(t, cfg, Options{}, bucket)
	if err != nil {
		t.Fatalf("Run over a stale lock: %v", err)
	}
	if got := actionNamed(t, actions, "tags").Action; got != ActionCreated {
		t.Errorf("tags = %q, want %q", got, ActionCreated)
	}
	if got := countCalls(bucket, "DeleteObject "+testBucket+"/"+lockObject); got != 1 {
		t.Errorf("lock releases = %d, want 1", got)
	}
}

func TestSetupReleasesTheLockWhenAStepFails(t *testing.T) {
	cfg := setupConfig(t, "")
	bucket := &fakes.FakeBucket{}
	bucket.SetError("PutEncryption", awsapi.ErrAccessDenied)

	actions, err := runSetup(t, cfg, Options{}, bucket)

	wantAWSError(t, err)
	if got := actionNamed(t, actions, "encryption").Action; got != ActionFailed {
		t.Errorf("encryption = %q, want %q", got, ActionFailed)
	}
	if got := countCalls(bucket, "DeleteObject "+testBucket+"/"+lockObject); got != 1 {
		t.Errorf("lock releases = %d, want 1", got)
	}
}

func TestSetupTakesTheLockAfterEnablingVersioning(t *testing.T) {
	cfg := setupConfig(t, "")
	bucket := &fakes.FakeBucket{}

	if _, err := runSetup(t, cfg, Options{}, bucket); err != nil {
		t.Fatalf("Run: %v", err)
	}
	versioningAt, lockAt := -1, -1
	for index, call := range bucket.Calls {
		if call == "PutVersioning "+testBucket && versioningAt < 0 {
			versioningAt = index
		}
		if call == "PutObject "+testBucket+"/"+lockObject && lockAt < 0 {
			lockAt = index
		}
	}
	if versioningAt < 0 || lockAt < 0 || versioningAt > lockAt {
		t.Errorf("versioning at %d, lock at %d, want versioning enabled before the lock is taken", versioningAt, lockAt)
	}
}

func TestCheckAccountAcceptsTheConfiguredAccount(t *testing.T) {
	cfg := setupConfig(t, "")
	sts := &fakes.FakeSTS{}
	sts.SeedIdentity(awsapi.Identity{Account: testAccount, ARN: testHolder})

	identity, err := CheckAccount(context.Background(), cfg, Ports{STS: sts})

	if err != nil {
		t.Fatalf("CheckAccount: %v", err)
	}
	if identity.ARN != testHolder {
		t.Errorf("identity = %+v, want the caller ARN", identity)
	}
	if calls := sts.Calls; !slices.Equal(calls, []string{"CallerIdentity"}) {
		t.Errorf("STS calls = %v, want one CallerIdentity", calls)
	}
}

func TestCheckAccountRefusesAnotherAccount(t *testing.T) {
	cfg := setupConfig(t, "")
	sts := &fakes.FakeSTS{}
	sts.SeedIdentity(awsapi.Identity{Account: "999999999999", ARN: "arn:aws:iam::999999999999:user/ci"})
	bucket := &fakes.FakeBucket{}

	_, err := CheckAccount(context.Background(), cfg, Ports{STS: sts, Bucket: bucket})

	wantUsageError(t, err, "999999999999")
	if !strings.Contains(err.Error(), testAccount) {
		t.Errorf("error = %q, want both accounts named", err)
	}
	if len(bucket.Calls) != 0 {
		t.Errorf("bucket calls = %v, want none before the account check passes", bucket.Calls)
	}
}

func TestCheckAccountWrapsAnIdentityFailureAsAnAWSError(t *testing.T) {
	cfg := setupConfig(t, "")
	sts := &fakes.FakeSTS{}
	sts.SetError("CallerIdentity", awsapi.ErrAccessDenied)

	_, err := CheckAccount(context.Background(), cfg, Ports{STS: sts})

	wantAWSError(t, err)
}
