package state

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// LockStaleAfter is the age after which a lock object is stale.
const LockStaleAfter = 30 * time.Minute

// LockStatus is what lock status reports about a .tflock object.
type LockStatus struct {
	Present bool
	Body    string
	Holder  string
	Since   time.Time
	Age     time.Duration
	Stale   bool
}

// LockBackup is the copy of the lock body and object metadata saved before a
// lock release deletes the object.
type LockBackup struct {
	Bucket       string    `json:"bucket"`
	Key          string    `json:"key"`
	VersionID    string    `json:"version_id"`
	ETag         string    `json:"etag,omitempty"`
	Size         int64     `json:"size"`
	LastModified time.Time `json:"last_modified"`
	Holder       string    `json:"holder"`
	Body         string    `json:"body"`
	SavedAt      time.Time `json:"saved_at"`
	Tool         string    `json:"tool"`
}

// lockDocument accepts both the tofuops lock document and the OpenTofu lock
// file fields so status can read either one.
type lockDocument struct {
	Holder  string `json:"holder"`
	Since   string `json:"since"`
	Who     string `json:"Who"`
	Created string `json:"Created"`
	ID      string `json:"ID"`
}

// Status reads the .tflock object of key. A missing object reports Present
// false. Stale is true when the lock is older than 30 minutes.
func Status(ctx context.Context, api awsapi.BucketAPI, bucket, key string) (LockStatus, error) {
	status, _, err := statusWithMeta(ctx, api, bucket, key)
	return status, err
}

// statusWithMeta returns the status and the HeadObject metadata.
func statusWithMeta(ctx context.Context, api awsapi.BucketAPI, bucket, key string) (LockStatus, awsapi.ObjectMeta, error) {
	lockKey := lockObjectKey(key)
	meta, err := api.HeadObject(ctx, bucket, lockKey, "")
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return LockStatus{}, awsapi.ObjectMeta{}, nil
		}
		return LockStatus{}, awsapi.ObjectMeta{}, awsError("read lock object "+lockKey, err)
	}
	_, body, err := api.GetObject(ctx, bucket, lockKey, meta.VersionID)
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return LockStatus{}, awsapi.ObjectMeta{}, nil
		}
		return LockStatus{}, awsapi.ObjectMeta{}, awsError("read lock object "+lockKey, err)
	}
	status := parseLockStatus(body, meta, time.Now().UTC())
	return status, meta, nil
}

// parseLockStatus extracts the holder and timestamp from the lock body, falling
// back to the object LastModified when the body carries neither.
func parseLockStatus(body []byte, meta awsapi.ObjectMeta, now time.Time) LockStatus {
	var document lockDocument
	_ = json.Unmarshal(body, &document)
	holder := firstNonEmpty(document.Holder, document.Who, document.ID)
	since := parseLockTime(document.Since)
	if since.IsZero() {
		since = parseLockTime(document.Created)
	}
	if since.IsZero() {
		since = meta.LastModified
	}
	age := time.Duration(0)
	if !since.IsZero() {
		age = now.Sub(since)
		if age < 0 {
			age = 0
		}
	}
	return LockStatus{
		Present: true,
		Body:    string(body),
		Holder:  holder,
		Since:   since,
		Age:     age,
		Stale:   age > LockStaleAfter,
	}
}

// firstNonEmpty returns the first non-empty string.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// parseLockTime parses an RFC3339 timestamp, returning the zero time when the
// value is empty or invalid.
func parseLockTime(value string) time.Time {
	if value == "" {
		return time.Time{}
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}
	}
	return parsed
}

// Release approves, copies the lock body and metadata under
// <backupDir>/<env>/locks/<ts>.lock.json, then deletes the current lock version
// only. It returns the backup path. The approval is enforced before any AWS
// call and a failed backup never deletes.
func Release(ctx context.Context, api awsapi.BucketAPI, bucket, key, env, project string, approval Approval) (string, error) {
	if err := Require(approval); err != nil {
		return "", err
	}
	lockKey := lockObjectKey(key)
	status, meta, err := statusWithMeta(ctx, api, bucket, key)
	if err != nil {
		return "", err
	}
	if !status.Present {
		return "", exitcode.Usagef("no lock object at %s", lockKey)
	}
	printLockBody(approval.Stdout, status.Body)
	backupPath, err := writeLockBackup(bucket, lockKey, env, project, status, meta)
	if err != nil {
		return "", err
	}
	if err := api.DeleteObject(ctx, bucket, lockKey, meta.VersionID); err != nil {
		return "", awsError("delete lock object "+lockKey, err)
	}
	return backupPath, nil
}

// writeLockBackup saves the lock body and object metadata before deletion.
func writeLockBackup(bucket, lockKey, env, project string, status LockStatus, meta awsapi.ObjectMeta) (string, error) {
	dir := filepath.Join(BackupDir(project), env, "locks")
	if err := ensureDir(dir); err != nil {
		return "", err
	}
	now := time.Now().UTC()
	backup := LockBackup{
		Bucket:       bucket,
		Key:          lockKey,
		VersionID:    meta.VersionID,
		ETag:         meta.ETag,
		Size:         meta.Size,
		LastModified: meta.LastModified,
		Holder:       status.Holder,
		Body:         status.Body,
		SavedAt:      now,
		Tool:         ToolName,
	}
	path := filepath.Join(dir, now.Format(backupLayout)+".lock.json")
	if err := writeJSONFile(path, backup); err != nil {
		return "", err
	}
	return path, nil
}

// printLockBody writes the lock body to stdout when one was supplied, ending it
// with a newline when the body has none.
func printLockBody(stdout io.Writer, body string) {
	if stdout == nil || body == "" {
		return
	}
	_, _ = io.WriteString(stdout, body)
	if !strings.HasSuffix(body, "\n") {
		_, _ = io.WriteString(stdout, "\n")
	}
}

// ReadLockBackup reads a lock backup written by Release.
func ReadLockBackup(path string) (LockBackup, error) {
	data, err := os.ReadFile(path) //nolint:gosec // the backup path is returned by Release.
	if err != nil {
		return LockBackup{}, exitcode.AWSf("read lock backup %s: %v", path, err)
	}
	var backup LockBackup
	if err := json.Unmarshal(data, &backup); err != nil {
		return LockBackup{}, exitcode.AWSf("decode lock backup %s: %v", path, err)
	}
	return backup, nil
}

// lockObjectKey returns the S3 lock object key of a state key.
func lockObjectKey(key string) string {
	return key + ".tflock"
}
