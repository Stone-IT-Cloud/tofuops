package backend

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// lockFixture returns a fake bucket holding the state bucket and, when since is
// not zero, an existing lock object written at that instant.
func lockFixture(t *testing.T, since time.Time) *fakes.FakeBucket {
	t.Helper()
	bucket := &fakes.FakeBucket{}
	bucket.SeedBucket(testBucket, testRegion)
	bucket.SeedVersioning(testBucket, awsapi.VersioningEnabled)
	if !since.IsZero() {
		bucket.SeedObject(testBucket, lockObject, lockBodyAt(testHolder, since))
	}
	return bucket
}

// lockBodyAt renders the lock document a holder wrote at since.
func lockBodyAt(holder string, since time.Time) []byte {
	return []byte(`{"holder":"` + holder + `","since":"` + since.UTC().Format(time.RFC3339) + `","ttl_seconds":900}`)
}

func TestAcquireWritesTheLockObjectAndReleaseDeletesIt(t *testing.T) {
	bucket := lockFixture(t, time.Time{})

	release, err := Acquire(context.Background(), bucket, testBucket, testHolder)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	meta, body, err := bucket.GetObject(context.Background(), testBucket, lockObject, "")
	if err != nil {
		t.Fatalf("GetObject: %v", err)
	}
	if meta.VersionID == "" {
		t.Error("the lock object has no version ID")
	}
	for _, want := range []string{`"holder":"` + testHolder + `"`, `"ttl_seconds":900`, `"since":"`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("lock body %s does not contain %s", body, want)
		}
	}

	if err := release(); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, err := bucket.HeadObject(context.Background(), testBucket, lockObject, ""); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("lock object still readable after release: %v", err)
	}
	for _, call := range bucket.Calls {
		if strings.HasPrefix(call, "Delete") && call != "DeleteObject "+testBucket+"/"+lockObject {
			t.Errorf("release issued %q, want only a delete of the lock object", call)
		}
	}
}

// lastPutOptions returns the options of the newest PutObject of key.
func lastPutOptions(t *testing.T, bucket *fakes.FakeBucket, key string) awsapi.PutOptions {
	t.Helper()
	for index := len(bucket.Puts) - 1; index >= 0; index-- {
		if bucket.Puts[index].Key == key {
			return bucket.Puts[index].Options
		}
	}
	t.Fatalf("no PutObject of %s recorded", key)
	return awsapi.PutOptions{}
}

func TestAcquireWritesTheLockWithExplicitAES256(t *testing.T) {
	bucket := lockFixture(t, time.Time{})
	release, err := Acquire(context.Background(), bucket, testBucket, testHolder)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if err := release(); err != nil {
		t.Fatalf("release: %v", err)
	}
	if got := lastPutOptions(t, bucket, lockObject).ServerSideEncryption; got != awsapi.EncryptionAES256 {
		t.Errorf("lock ServerSideEncryption = %q, want %q", got, awsapi.EncryptionAES256)
	}
}

func TestAcquireRefusesAFreshLockNamingHolderSinceAndAge(t *testing.T) {
	since := time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Second)
	bucket := lockFixture(t, since)

	_, err := Acquire(context.Background(), bucket, testBucket, testHolder)

	wantUsageError(t, err, "lock")
	if !strings.Contains(err.Error(), testHolder) {
		t.Errorf("error = %q, want the holder ARN", err)
	}
	if !strings.Contains(err.Error(), since.Format(time.RFC3339)) {
		t.Errorf("error = %q, want the since timestamp", err)
	}
	if !regexp.MustCompile(`\(\d+m\d+s ago\)`).MatchString(err.Error()) {
		t.Errorf("error = %q, want the age of the lock", err)
	}
	if calls := bucket.MutatingCalls(); len(calls) != 1 {
		t.Errorf("mutating calls = %v, want only the refused PutObject", calls)
	}
}

func TestAcquireReplacesAStaleLock(t *testing.T) {
	bucket := lockFixture(t, time.Now().UTC().Add(-20*time.Minute))

	release, err := Acquire(context.Background(), bucket, testBucket, testHolder)
	if err != nil {
		t.Fatalf("Acquire over a stale lock: %v", err)
	}
	if _, body, getErr := bucket.GetObject(context.Background(), testBucket, lockObject, ""); getErr != nil {
		t.Fatalf("GetObject: %v", getErr)
	} else if !strings.Contains(string(body), testHolder) {
		t.Errorf("lock body = %s, want the new holder", body)
	}
	if err := release(); err != nil {
		t.Fatalf("release: %v", err)
	}
}

func TestAcquireRetriesTheAgeCheckOnceWhenTheReplacementKeepsFailing(t *testing.T) {
	bucket := lockFixture(t, time.Now().UTC().Add(-20*time.Minute))
	bucket.SetError("PutObject", awsapi.ErrPreconditionFailed)

	_, err := Acquire(context.Background(), bucket, testBucket, testHolder)

	wantAWSError(t, err)
	reads := 0
	for _, call := range bucket.Calls {
		if call == "GetObject "+testBucket+"/"+lockObject {
			reads++
		}
	}
	if reads != 2 {
		t.Errorf("lock reads = %d, want the age check retried once", reads)
	}
}

func TestAcquireTreatsAnUnreadableLockBodyAsStale(t *testing.T) {
	bucket := &fakes.FakeBucket{}
	bucket.SeedBucket(testBucket, testRegion)
	bucket.SeedVersioning(testBucket, awsapi.VersioningEnabled)
	bucket.SeedObject(testBucket, lockObject, []byte("not json"))

	release, err := Acquire(context.Background(), bucket, testBucket, testHolder)

	if err != nil {
		t.Fatalf("Acquire over an unreadable lock: %v", err)
	}
	if err := release(); err != nil {
		t.Fatalf("release: %v", err)
	}
}

func TestAcquireReplacesAStaleLockWhoseReadHasNoVersionID(t *testing.T) {
	bucket := &fakes.FakeBucket{}
	bucket.SeedBucket(testBucket, testRegion)
	bucket.SeedObjectVersion(testBucket, lockObject,
		awsapi.ObjectVersion{VersionID: ""}, lockBodyAt(testHolder, time.Now().UTC().Add(-20*time.Minute)))

	release, err := Acquire(context.Background(), bucket, testBucket, testHolder)

	if err != nil {
		t.Fatalf("Acquire over an unversioned stale lock: %v", err)
	}
	if _, body, getErr := bucket.GetObject(context.Background(), testBucket, lockObject, ""); getErr != nil {
		t.Fatalf("GetObject: %v", getErr)
	} else if !strings.Contains(string(body), testHolder) {
		t.Errorf("lock body = %s, want the new holder", body)
	}
	for _, call := range bucket.MutatingCalls() {
		if call == "DeleteObject "+testBucket+"/"+lockObject {
			t.Errorf("a stale takeover deleted the lock before releasing it: %v", bucket.MutatingCalls())
		}
	}
	if err := release(); err != nil {
		t.Fatalf("release: %v", err)
	}
}

func TestAcquireDoesNotReplaceALockThatChangedAfterTheStaleRead(t *testing.T) {
	bucket := lockFixture(t, time.Now().UTC().Add(-20*time.Minute))
	bucket.SetError("PutObject", awsapi.ErrPreconditionFailed)

	_, err := Acquire(context.Background(), bucket, testBucket, testHolder)

	wantAWSError(t, err)
	for _, call := range bucket.MutatingCalls() {
		if call == "DeleteObject "+testBucket+"/"+lockObject {
			t.Errorf("a lost replacement race deleted the lock: %v", bucket.MutatingCalls())
		}
	}
}

func TestReleaseRefusesALockWithNoVersionID(t *testing.T) {
	bucket := lockFixture(t, time.Time{})
	release := releaseLock(context.Background(), bucket, testBucket, "")

	err := release()

	if err == nil {
		t.Fatal("release of a lock with no version ID succeeded, want an error")
	}
	if got := countCall(bucket, "DeleteObject "+testBucket+"/"+lockObject); got != 0 {
		t.Errorf("deletes = %d, want none: deleting by key leaves a delete marker that hides a successor's lock", got)
	}
}

// countCall returns how many recorded calls equal want.
func countCall(bucket *fakes.FakeBucket, want string) int {
	total := 0
	for _, call := range bucket.Calls {
		if call == want {
			total++
		}
	}
	return total
}

func wantUsageError(t *testing.T, err error, contains string) {
	t.Helper()
	var coded *exitcode.Error
	if !errors.As(err, &coded) {
		t.Fatalf("error = %v, want an exitcode.Error", err)
	}
	if coded.Code != exitcode.Usage {
		t.Fatalf("exit code = %d, want %d (%v)", coded.Code, exitcode.Usage, err)
	}
	if !strings.Contains(err.Error(), contains) {
		t.Errorf("error = %q, want it to contain %q", err, contains)
	}
}

func wantAWSError(t *testing.T, err error) {
	t.Helper()
	var coded *exitcode.Error
	if !errors.As(err, &coded) {
		t.Fatalf("error = %v, want an exitcode.Error", err)
	}
	if coded.Code != exitcode.AWS {
		t.Fatalf("exit code = %d, want %d (%v)", coded.Code, exitcode.AWS, err)
	}
}
