package backend

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// Lock object and timing constants.
const (
	// lockObjectKey is the object holding the setup lock, inside the state
	// bucket.
	lockObjectKey = "tofuops/setup.lock"
	// lockContentType is the MIME type of the lock document.
	lockContentType = "application/json"
	// lockTTLSeconds is the ttl_seconds the lock document advertises.
	lockTTLSeconds = 900
	// lockAttempts is how often the stale check runs: once, and once more when
	// another writer changed the lock in between.
	lockAttempts = 2
)

// lockStaleAfter is the age at which a lock is stale and may be replaced.
const lockStaleAfter = 15 * time.Minute

// lockDocument is the body of the lock object.
type lockDocument struct {
	Holder     string `json:"holder"`
	Since      string `json:"since"`
	TTLSeconds int    `json:"ttl_seconds"`
}

// Acquire takes the setup lock object of the bucket named name for holder. It
// returns the function that releases the lock, or a usage error (exit 2) naming
// the holder, its since timestamp and the age when another run holds a lock
// younger than 15 minutes. A stale lock is replaced conditionally on the ETag it
// was read from, retrying the age check once when that write loses a race.
func Acquire(ctx context.Context, bucket awsapi.BucketAPI, name, holder string) (func() error, error) {
	meta, err := putLock(ctx, bucket, name, holder, awsapi.PutOptions{IfNoneMatch: "*"})
	if err == nil {
		return releaseLock(ctx, bucket, name, meta.VersionID), nil
	}
	if !errors.Is(err, awsapi.ErrPreconditionFailed) {
		return nil, awsError("put the setup lock "+lockObjectKey+" in "+name, err)
	}
	meta, err = replaceStaleLock(ctx, bucket, name, holder)
	if err != nil {
		return nil, err
	}
	return releaseLock(ctx, bucket, name, meta.VersionID), nil
}

// releaseLock returns the function that deletes the lock version this run wrote.
// It is the only delete call in the setup package, and it deletes the lock
// object only. A lock write that returned no version ID (a bucket without
// versioning, which Run prevents by enabling it before locking) refuses to
// release instead of deleting by key, because that would leave a delete marker
// that hides a successor's lock. The context outlives a cancelled run so an
// interrupted setup still releases its lock.
func releaseLock(ctx context.Context, bucket awsapi.BucketAPI, name, versionID string) func() error {
	return func() error {
		if versionID == "" {
			return exitcode.AWSf("release the setup lock %s in %s: the lock write returned no version ID, so the version this run wrote cannot be removed",
				lockObjectKey, name)
		}
		if err := bucket.DeleteObject(context.WithoutCancel(ctx), name, lockObjectKey, versionID); err != nil {
			return awsError("release the setup lock "+lockObjectKey+" in "+name, err)
		}
		return nil
	}
}

// replaceStaleLock reads the lock and replaces it when it is stale. A
// conditional write that loses the race retries the age check once.
func replaceStaleLock(ctx context.Context, bucket awsapi.BucketAPI, name, holder string) (awsapi.ObjectMeta, error) {
	for range lockAttempts {
		meta, err := replaceIfStale(ctx, bucket, name, holder)
		if !errors.Is(err, awsapi.ErrPreconditionFailed) {
			return meta, err
		}
	}
	return awsapi.ObjectMeta{}, exitcode.AWSf("replace the stale setup lock %s in %s: the object keeps changing", lockObjectKey, name)
}

// replaceIfStale refuses a fresh lock and replaces a stale one, conditional on
// the ETag it read: a writer that lost the race fails with
// ErrPreconditionFailed instead of replacing a lock another run just took. A
// lock that disappeared in between is taken afresh.
func replaceIfStale(ctx context.Context, bucket awsapi.BucketAPI, name, holder string) (awsapi.ObjectMeta, error) {
	meta, body, err := bucket.GetObject(ctx, name, lockObjectKey, "")
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return putLock(ctx, bucket, name, holder, awsapi.PutOptions{IfNoneMatch: "*"})
		}
		return awsapi.ObjectMeta{}, awsError("read the setup lock "+lockObjectKey+" in "+name, err)
	}
	if err := checkStale(name, body, time.Now()); err != nil {
		return awsapi.ObjectMeta{}, err
	}
	return putLock(ctx, bucket, name, holder, awsapi.PutOptions{IfMatch: meta.ETag})
}

// checkStale returns the refusal of a fresh lock: an exit-2 error naming the
// holder, its since timestamp and the age. A lock document this build cannot
// read is treated as stale, so a corrupt object never blocks setup forever.
func checkStale(name string, body []byte, now time.Time) error {
	var document lockDocument
	if err := json.Unmarshal(body, &document); err != nil {
		return nil
	}
	since, err := time.Parse(time.RFC3339, document.Since)
	if err != nil {
		return nil
	}
	age := now.Sub(since)
	if age >= lockStaleAfter {
		return nil
	}
	return exitcode.Usagef("the setup lock %s in %s is held by %s since %s (%s ago); a lock goes stale after %s",
		lockObjectKey, name, document.Holder, document.Since, age.Round(time.Second), lockStaleAfter)
}

// putLock writes the lock document under the given condition: an empty
// condition writes unconditionally. Acquire writes with IfNoneMatch "*", which
// is what makes the first acquire exclusive; a stale takeover writes with
// IfMatch on the ETag it read. The object is always written with explicit
// AES256 server-side encryption, so taking the lock never depends on the bucket
// default encryption. The returned metadata carries the version this run wrote,
// so release deletes exactly that version.
func putLock(ctx context.Context, bucket awsapi.BucketAPI, name, holder string, condition awsapi.PutOptions) (awsapi.ObjectMeta, error) {
	document := lockDocument{
		Holder:     holder,
		Since:      time.Now().UTC().Format(time.RFC3339),
		TTLSeconds: lockTTLSeconds,
	}
	body, err := json.Marshal(document)
	if err != nil {
		return awsapi.ObjectMeta{}, exitcode.AWSf("encode the setup lock document: %v", err)
	}
	condition.ContentType = lockContentType
	condition.ServerSideEncryption = awsapi.EncryptionAES256
	meta, err := bucket.PutObject(ctx, name, lockObjectKey, body, condition)
	if err != nil {
		return awsapi.ObjectMeta{}, err
	}
	return meta, nil
}
