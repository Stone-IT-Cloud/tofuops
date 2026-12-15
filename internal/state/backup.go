package state

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// EnvBackupDir names the environment variable that overrides the backup root.
const EnvBackupDir = "TOFUOPS_BACKUP_DIR"

// ToolName identifies the tool in manifests and lock backups.
const ToolName = "tofuops"

// backupLayout is a compact UTC RFC3339Nano timestamp, safe in file names on
// every supported platform and sortable chronologically.
const backupLayout = "20060102T150405.000000000Z"

// Backup file suffixes and shared names.
const (
	stateSuffix   = ".tfstate"
	manifestExt   = ".json"
	latestFile    = "latest.json"
	restorePrefix = "restore-"
)

// Manifest is the record of one backed-up state version. RestoreResult is an
// alias of Manifest carrying FromVersionID, NewVersionID and
// PreviousVersionID for a restore.
type Manifest struct {
	Bucket            string    `json:"bucket"`
	Key               string    `json:"key"`
	Region            string    `json:"region,omitempty"`
	VersionID         string    `json:"version_id"`
	ETag              string    `json:"etag,omitempty"`
	SHA256            string    `json:"sha256"`
	Size              int64     `json:"size"`
	DownloadedAt      time.Time `json:"downloaded_at"`
	Tool              string    `json:"tool"`
	Path              string    `json:"path,omitempty"`
	DeleteMarker      bool      `json:"delete_marker,omitempty"`
	FromVersionID     string    `json:"from_version_id,omitempty"`
	NewVersionID      string    `json:"new_version_id,omitempty"`
	PreviousVersionID string    `json:"previous_version_id,omitempty"`
}

// BackupIndex is the index.json written by BackupAllVersions.
type BackupIndex struct {
	Prefix        string    `json:"prefix"`
	Total         int       `json:"total"`
	Versions      int       `json:"versions"`
	DeleteMarkers int       `json:"delete_markers"`
	GeneratedAt   time.Time `json:"generated_at"`
}

// BackupDir returns the backup root: $TOFUOPS_BACKUP_DIR when set, else
// .tofuops/backups/<project> relative to the current working directory.
func BackupDir(project string) string {
	if root := os.Getenv(EnvBackupDir); root != "" {
		return root
	}
	return filepath.Join(".tofuops", "backups", project)
}

// BackupState downloads the latest state object, writes a .tfstate copy, its
// .json manifest and the latest.json pointer, prunes old backups under
// retention and fails closed on any read or write error. An empty state body
// fails without writing a file. It returns the manifest and how many old
// backup pairs were pruned.
func BackupState(ctx context.Context, api awsapi.BucketAPI, bucket, key, env, project string, retention Retention) (Manifest, int, error) {
	meta, body, err := api.GetObject(ctx, bucket, key, "")
	if err != nil {
		return Manifest{}, 0, awsError("read state object "+key, err)
	}
	if len(body) == 0 {
		return Manifest{}, 0, exitcode.AWSf("state object %s is empty", key)
	}
	now := time.Now().UTC()
	dir := filepath.Join(BackupDir(project), env)
	manifest := newManifest(bucket, key, meta, body, now)
	base := backupBase(now, meta.VersionID)
	if err = writeBackupFiles(dir, base, &manifest, body); err != nil {
		return Manifest{}, 0, err
	}
	if err = writeLatest(dir, manifest); err != nil {
		return Manifest{}, 0, err
	}
	pruned, err := PruneBackups(dir, retention, now, base)
	if err != nil {
		return Manifest{}, 0, err
	}
	return manifest, pruned, nil
}

// BackupAllVersions downloads every version under prefix, records delete
// markers in the returned manifests and writes index.json with the counts.
func BackupAllVersions(ctx context.Context, api awsapi.BucketAPI, bucket, prefix, outDir string) ([]Manifest, error) {
	versions, err := api.ListObjectVersions(ctx, bucket, prefix)
	if err != nil {
		return nil, awsError("list object versions under "+prefix, err)
	}
	if err := ensureDir(outDir); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	manifests := make([]Manifest, 0, len(versions))
	var index BackupIndex
	index.Prefix = prefix
	index.GeneratedAt = now
	for _, version := range versions {
		manifest, backupErr := backupVersion(ctx, api, bucket, outDir, version, now)
		if backupErr != nil {
			return nil, backupErr
		}
		manifests = append(manifests, manifest)
		if version.DeleteMarker {
			index.DeleteMarkers++
		} else {
			index.Versions++
		}
	}
	index.Total = len(manifests)
	if err := writeJSONFile(filepath.Join(outDir, "index.json"), index); err != nil {
		return nil, err
	}
	return manifests, nil
}

// LatestBackup reads <backupDir>/<env>/latest.json. An optional project names
// the default backup root; without it the environment override or the project
// directories under .tofuops/backups are used.
func LatestBackup(env string, project ...string) (Manifest, error) {
	dir, err := latestBackupDir(env, project...)
	if err != nil {
		return Manifest{}, err
	}
	path := filepath.Join(dir, env, latestFile)
	data, err := os.ReadFile(path) //nolint:gosec // the backup path is owned by the contract.
	if err != nil {
		return Manifest{}, exitcode.AWSf("read latest backup %s: %v", path, err)
	}
	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return Manifest{}, exitcode.AWSf("decode latest backup %s: %v", path, err)
	}
	return manifest, nil
}

// backupVersion backs up one listed version: it downloads the body of a live
// version and records a delete marker without a state file.
func backupVersion(ctx context.Context, api awsapi.BucketAPI, bucket, outDir string, version awsapi.ObjectVersion, now time.Time) (Manifest, error) {
	base := backupBase(now, version.Key+"-"+version.VersionID)
	if version.DeleteMarker {
		manifest := Manifest{
			Bucket:       bucket,
			Key:          version.Key,
			VersionID:    version.VersionID,
			Size:         version.Size,
			DownloadedAt: now,
			Tool:         ToolName,
			DeleteMarker: true,
		}
		path := filepath.Join(outDir, base+manifestExt)
		if err := writeJSONFile(path, &manifest); err != nil {
			return Manifest{}, err
		}
		return manifest, nil
	}
	meta, body, err := api.GetObject(ctx, bucket, version.Key, version.VersionID)
	if err != nil {
		return Manifest{}, awsError("read state version "+version.VersionID, err)
	}
	if len(body) == 0 {
		return Manifest{}, exitcode.AWSf("state object %s is empty", version.Key)
	}
	manifest := newManifest(bucket, version.Key, meta, body, now)
	if err := writeBackupFiles(outDir, base, &manifest, body); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

// newManifest builds the manifest of a downloaded body.
func newManifest(bucket, key string, meta awsapi.ObjectMeta, body []byte, now time.Time) Manifest {
	return Manifest{
		Bucket:       bucket,
		Key:          key,
		VersionID:    meta.VersionID,
		ETag:         meta.ETag,
		SHA256:       hashBody(body),
		Size:         int64(len(body)),
		DownloadedAt: now,
		Tool:         ToolName,
	}
}

// backupBase builds the file base of a backup from its timestamp and version.
func backupBase(now time.Time, label string) string {
	return now.UTC().Format(backupLayout) + "-" + sanitizeFilePart(label)
}

// sanitizeFilePart makes an object key or version ID safe in a file name.
func sanitizeFilePart(value string) string {
	replacer := strings.NewReplacer("/", "_", "\\", "_", ":", "_", " ", "_")
	cleaned := replacer.Replace(value)
	if cleaned == "" {
		return "unversioned"
	}
	return cleaned
}

// hashBody returns the lowercase hex SHA-256 of body.
func hashBody(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// writeBackupFiles writes the .tfstate copy and its .json manifest under dir.
func writeBackupFiles(dir, base string, manifest *Manifest, body []byte) error {
	if err := ensureDir(dir); err != nil {
		return err
	}
	statePath := filepath.Join(dir, base+stateSuffix)
	manifest.Path = statePath
	if err := writePrivateFile(statePath, body); err != nil {
		return exitcode.AWSf("write state backup %s: %v", statePath, err)
	}
	if err := writeJSONFile(filepath.Join(dir, base+manifestExt), manifest); err != nil {
		return err
	}
	return nil
}

// writeLatest updates the latest.json pointer of dir.
func writeLatest(dir string, manifest Manifest) error {
	return writeJSONFile(filepath.Join(dir, latestFile), manifest)
}

// writeJSONFile marshals value and writes it with mode 0600.
func writeJSONFile(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return exitcode.AWSf("encode %s: %v", path, err)
	}
	data = append(data, '\n')
	if err := writePrivateFile(path, data); err != nil {
		return exitcode.AWSf("write %s: %v", path, err)
	}
	return nil
}

// ensureDir creates dir with mode 0700.
func ensureDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return exitcode.AWSf("create backup directory %s: %v", dir, err)
	}
	return nil
}

// writePrivateFile writes data to path with mode 0600 and no process stdio.
func writePrivateFile(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) //nolint:gosec // backup paths are fixed by the contract.
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

// latestBackupDir resolves the backup root for LatestBackup.
func latestBackupDir(env string, project ...string) (string, error) {
	if len(project) > 0 {
		return BackupDir(project[0]), nil
	}
	if root := os.Getenv(EnvBackupDir); root != "" {
		return root, nil
	}
	entries, err := os.ReadDir(filepath.Join(".tofuops", "backups"))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", exitcode.AWSf("no backup directory for environment %s; set %s", env, EnvBackupDir)
		}
		return "", exitcode.AWSf("read the backup directory: %v", err)
	}
	roots := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			roots = append(roots, filepath.Join(".tofuops", "backups", entry.Name()))
		}
	}
	slices.Sort(roots)
	for _, root := range roots {
		if _, statErr := os.Stat(filepath.Join(root, env, latestFile)); statErr == nil {
			return root, nil
		}
	}
	return "", exitcode.AWSf("no backup found for environment %s", env)
}

// awsError marks a port failure as an AWS, IO or network error (exit 4) unless
// it is already classified.
func awsError(op string, err error) error {
	if err == nil {
		return nil
	}
	var coded *exitcode.Error
	if errors.As(err, &coded) {
		return err
	}
	return exitcode.AWSf("%s: %w", op, err)
}
