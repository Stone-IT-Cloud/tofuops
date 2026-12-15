package state

import (
	"context"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// RestoreResult is the manifest a restore returns: the restored version, the
// new version created and the pre-restore backup of the current state.
type RestoreResult = Manifest

// List returns the versions of exactly key, newest first.
func List(ctx context.Context, api awsapi.BucketAPI, bucket, key string) ([]awsapi.ObjectVersion, error) {
	versions, err := api.ListObjectVersions(ctx, bucket, key)
	if err != nil {
		return nil, awsError("list state versions of "+key, err)
	}
	exact := make([]awsapi.ObjectVersion, 0, len(versions))
	for _, version := range versions {
		if version.Key == key {
			exact = append(exact, version)
		}
	}
	// The port returns oldest first per key; reverse before a stable sort so
	// identical timestamps keep newest first as well.
	slices.Reverse(exact)
	sort.SliceStable(exact, func(i, j int) bool {
		return exact[i].LastModified.After(exact[j].LastModified)
	})
	return exact, nil
}

// Restore writes a previous version of the state object back as a new version,
// after backing up the current state first. The approval is enforced before
// any API call and the pre-restore backup fails closed.
func Restore(ctx context.Context, api awsapi.BucketAPI, bucket, key, env, project, versionID string, approval Approval) (RestoreResult, error) {
	if err := Require(approval); err != nil {
		return RestoreResult{}, err
	}
	versions, err := List(ctx, api, bucket, key)
	if err != nil {
		return RestoreResult{}, err
	}
	if !versionExists(versions, versionID) {
		return RestoreResult{}, exitcode.Usagef("state version %q does not exist for %s", versionID, key)
	}
	current, _, err := BackupState(ctx, api, bucket, key, env, project, DefaultRetention())
	if err != nil {
		return RestoreResult{}, err
	}
	restored, body, err := readRestoredVersion(ctx, api, bucket, key, versionID)
	if err != nil {
		return RestoreResult{}, err
	}
	restoredAt := nextRestoreTime(current.DownloadedAt)
	restoredManifest := newManifest(bucket, key, restored, body, restoredAt)
	restoredManifest.FromVersionID = versionID
	restoreDir := filepath.Join(BackupDir(project), env)
	restoreBase := restorePrefix + restoredAt.UTC().Format(backupLayout)
	if writeErr := writeBackupFiles(restoreDir, restoreBase, &restoredManifest, body); writeErr != nil {
		return RestoreResult{}, writeErr
	}
	putMeta, err := api.PutObject(ctx, bucket, key, body, awsapi.PutOptions{})
	if err != nil {
		return RestoreResult{}, awsError("write restored state object "+key, err)
	}
	return restoreResult(restoredManifest, current, putMeta, versionID), nil
}

// versionExists reports whether versionID is a live version of the key.
func versionExists(versions []awsapi.ObjectVersion, versionID string) bool {
	return slices.ContainsFunc(versions, func(version awsapi.ObjectVersion) bool {
		return version.VersionID == versionID && !version.DeleteMarker
	})
}

// readRestoredVersion downloads the requested old version and rejects an empty
// body fail-closed.
func readRestoredVersion(ctx context.Context, api awsapi.BucketAPI, bucket, key, versionID string) (awsapi.ObjectMeta, []byte, error) {
	meta, body, err := api.GetObject(ctx, bucket, key, versionID)
	if err != nil {
		return awsapi.ObjectMeta{}, nil, awsError("read state version "+versionID, err)
	}
	if len(body) == 0 {
		return awsapi.ObjectMeta{}, nil, exitcode.AWSf("state object %s is empty", key)
	}
	return meta, body, nil
}

// nextRestoreTime returns a timestamp strictly after the pre-restore backup so
// the two backup files keep chronological order even on a coarse clock.
func nextRestoreTime(previous time.Time) time.Time {
	now := time.Now().UTC()
	if !now.After(previous) {
		return previous.Add(time.Nanosecond)
	}
	return now
}

// restoreResult assembles the returned manifest: the old content hash, the
// pre-restore backup path and the new S3 version ID.
func restoreResult(restored Manifest, current Manifest, put awsapi.ObjectMeta, versionID string) RestoreResult {
	result := restored
	result.Path = current.Path
	result.PreviousVersionID = current.VersionID
	result.VersionID = put.VersionID
	result.NewVersionID = put.VersionID
	result.FromVersionID = versionID
	result.ETag = put.ETag
	result.Tool = ToolName
	return result
}
