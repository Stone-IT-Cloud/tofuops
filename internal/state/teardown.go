package state

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// Teardown file naming and manifest defaults.
const (
	teardownIndexFile     = "index.json"
	teardownObjectExt     = ".obj"
	teardownKeyHashLength = 12
	teardownSchemaVersion = 1
)

// TeardownOptions are the inputs of one state bucket teardown.
type TeardownOptions struct {
	// DryRun lists the versions and reports the counts and backup path without
	// downloading, writing or deleting anything.
	DryRun bool
	// Approval is the typed confirmation contract enforced before any delete.
	Approval Approval
	// Stderr receives the human summary so stdout stays one JSON document.
	Stderr io.Writer
}

// TeardownObject is one entry of the teardown index.json manifest. A delete
// marker carries no backup file and an empty SHA256.
type TeardownObject struct {
	Key          string `json:"key"`
	VersionID    string `json:"version_id"`
	ETag         string `json:"etag"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256"`
	DeleteMarker bool   `json:"delete_marker"`
}

// TeardownIndex is the index.json manifest of a teardown backup directory.
type TeardownIndex struct {
	SchemaVersion int              `json:"schema_version"`
	Bucket        string           `json:"bucket"`
	Region        string           `json:"region"`
	StartedAt     time.Time        `json:"started_at"`
	FinishedAt    time.Time        `json:"finished_at"`
	Objects       []TeardownObject `json:"objects"`
}

// TeardownResult reports what a teardown backed up and deleted.
type TeardownResult struct {
	VersionsDeleted      int
	DeleteMarkersDeleted int
	BackupPath           string
	BucketDeleted        bool
}

// teardownCounts is the internal count of one version listing.
type teardownCounts struct {
	versions int
	markers  int
	bytes    int64
}

// Teardown downloads every version and delete marker of the state bucket into
// a teardown backup directory with an index manifest, requires approval, then
// deletes every version and the bucket itself. IAM roles, OIDC providers and
// KMS keys are never touched: the function only receives the bucket port. Any
// backup failure aborts before the first delete call.
func Teardown(ctx context.Context, api awsapi.BucketAPI, cfg *config.Config, opts TeardownOptions) (TeardownResult, error) {
	bucket := cfg.Bucket()
	started := time.Now().UTC()
	versions, err := api.ListObjectVersions(ctx, bucket, "")
	if err != nil {
		return TeardownResult{}, awsError("list object versions of "+bucket, err)
	}
	counts := countTeardownVersions(versions)
	backupPath := teardownBackupPath(bucket, started)
	if opts.DryRun {
		writeTeardownSummary(opts.Stderr, bucket, counts, backupPath)
		if approvalErr := Require(opts.Approval); approvalErr != nil {
			return TeardownResult{}, approvalErr
		}
		return TeardownResult{VersionsDeleted: counts.versions, DeleteMarkersDeleted: counts.markers, BackupPath: backupPath}, nil
	}
	if backupErr := writeTeardownBackup(ctx, api, bucket, cfg.Region, backupPath, versions, started, &counts); backupErr != nil {
		return TeardownResult{}, backupErr
	}
	writeTeardownSummary(opts.Stderr, bucket, counts, backupPath)
	if approvalErr := Require(opts.Approval); approvalErr != nil {
		return TeardownResult{}, approvalErr
	}
	return finishTeardown(ctx, api, bucket, backupPath, counts, versions)
}

// countTeardownVersions counts live versions, delete markers and listed bytes.
func countTeardownVersions(versions []awsapi.ObjectVersion) teardownCounts {
	var counts teardownCounts
	for _, version := range versions {
		if version.DeleteMarker {
			counts.markers++
			continue
		}
		counts.versions++
		counts.bytes += version.Size
	}
	return counts
}

// teardownBackupPath returns the backup directory of one run:
// <backupRoot>/<bucket>-teardown-<UTC timestamp>.
func teardownBackupPath(bucket string, now time.Time) string {
	return filepath.Join(BackupDir(""), bucket+"-teardown-"+now.UTC().Format(backupLayout))
}

// writeTeardownBackup creates the backup directory, downloads every live
// version and writes index.json. Any failure leaves no complete index and the
// caller issues no delete.
func writeTeardownBackup(ctx context.Context, api awsapi.BucketAPI, bucket, region, backupPath string, versions []awsapi.ObjectVersion, started time.Time, counts *teardownCounts) error {
	if err := ensureDir(backupPath); err != nil {
		return err
	}
	objects, downloaded, err := downloadTeardownVersions(ctx, api, bucket, backupPath, versions)
	if err != nil {
		return err
	}
	counts.bytes = downloaded
	index := TeardownIndex{
		SchemaVersion: teardownSchemaVersion,
		Bucket:        bucket,
		Region:        region,
		StartedAt:     started,
		FinishedAt:    time.Now().UTC(),
		Objects:       objects,
	}
	return writeJSONFile(filepath.Join(backupPath, teardownIndexFile), index)
}

// downloadTeardownVersions writes one raw object file per live version and
// records delete markers in the index without a file.
func downloadTeardownVersions(ctx context.Context, api awsapi.BucketAPI, bucket, backupPath string, versions []awsapi.ObjectVersion) ([]TeardownObject, int64, error) {
	objects := make([]TeardownObject, 0, len(versions))
	var total int64
	for _, version := range versions {
		object, written, err := downloadTeardownVersion(ctx, api, bucket, backupPath, version)
		if err != nil {
			return nil, 0, err
		}
		objects = append(objects, object)
		total += written
	}
	return objects, total, nil
}

// downloadTeardownVersion backs up one listed version verbatim.
func downloadTeardownVersion(ctx context.Context, api awsapi.BucketAPI, bucket, backupPath string, version awsapi.ObjectVersion) (TeardownObject, int64, error) {
	if version.DeleteMarker {
		return TeardownObject{
			Key:          version.Key,
			VersionID:    version.VersionID,
			ETag:         version.ETag,
			Size:         version.Size,
			DeleteMarker: true,
		}, 0, nil
	}
	meta, body, err := api.GetObject(ctx, bucket, version.Key, version.VersionID)
	if err != nil {
		return TeardownObject{}, 0, awsError("read state version "+version.VersionID, err)
	}
	path := filepath.Join(backupPath, teardownObjectName(version.Key, version.VersionID))
	if err := writePrivateFile(path, body); err != nil {
		return TeardownObject{}, 0, exitcode.AWSf("write teardown backup %s: %v", path, err)
	}
	etag := meta.ETag
	if etag == "" {
		etag = version.ETag
	}
	object := TeardownObject{
		Key:       version.Key,
		VersionID: version.VersionID,
		ETag:      etag,
		Size:      int64(len(body)),
		SHA256:    hashBody(body),
	}
	return object, int64(len(body)), nil
}

// teardownObjectName returns <key-sha256-short>-<versionID>.obj.
func teardownObjectName(key, versionID string) string {
	keyHash := hashBody([]byte(key))[:teardownKeyHashLength]
	return keyHash + "-" + sanitizeFilePart(versionID) + teardownObjectExt
}

// writeTeardownSummary writes the human summary to the injected writer so
// stdout remains one JSON document under --json.
func writeTeardownSummary(w io.Writer, bucket string, counts teardownCounts, backupPath string) {
	if w == nil {
		return
	}
	_, _ = fmt.Fprintf(w, "teardown %s: %d versions, %d delete markers, %d bytes, backup %s\n",
		bucket, counts.versions, counts.markers, counts.bytes, backupPath)
}

// finishTeardown deletes every version and delete marker, then the bucket. An
// empty listing deletes the bucket only when HeadBucket reports it exists.
func finishTeardown(ctx context.Context, api awsapi.BucketAPI, bucket, backupPath string, counts teardownCounts, versions []awsapi.ObjectVersion) (TeardownResult, error) {
	result := TeardownResult{
		VersionsDeleted:      counts.versions,
		DeleteMarkersDeleted: counts.markers,
		BackupPath:           backupPath,
	}
	if len(versions) == 0 {
		return deleteEmptyTeardownBucket(ctx, api, bucket, result)
	}
	if err := api.DeleteObjects(ctx, bucket, versions); err != nil {
		return TeardownResult{}, awsError("delete object versions of "+bucket, err)
	}
	if err := api.DeleteBucket(ctx, bucket); err != nil {
		return TeardownResult{}, awsError("delete bucket "+bucket, err)
	}
	result.BucketDeleted = true
	return result, nil
}

// deleteEmptyTeardownBucket deletes an empty bucket only when it still exists.
func deleteEmptyTeardownBucket(ctx context.Context, api awsapi.BucketAPI, bucket string, result TeardownResult) (TeardownResult, error) {
	if err := api.HeadBucket(ctx, bucket); err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return result, nil
		}
		return TeardownResult{}, awsError("head bucket "+bucket, err)
	}
	if err := api.DeleteBucket(ctx, bucket); err != nil {
		return TeardownResult{}, awsError("delete bucket "+bucket, err)
	}
	result.BucketDeleted = true
	return result, nil
}
