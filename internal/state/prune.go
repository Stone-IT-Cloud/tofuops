package state

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// Default retention bounds for local state backups.
const (
	DefaultKeepLast   = 20
	DefaultMaxAgeDays = 30
)

// Retention bounds the local state backups kept in one environment directory.
// A zero bound disables that bound; both zero is rejected by config validation.
type Retention struct {
	KeepLast   int
	MaxAgeDays int
}

// DefaultRetention returns the retention bounds used when no configuration is
// loaded.
func DefaultRetention() Retention {
	return Retention{KeepLast: DefaultKeepLast, MaxAgeDays: DefaultMaxAgeDays}
}

// backupCandidate is one complete backup pair found in an environment dir.
type backupCandidate struct {
	base string
	ts   time.Time
}

// PruneBackups removes the backup pairs of dir that are outside retention and
// returns how many pairs were removed. keepBase is the backup just written and
// is never pruned. Only regular `<timestamp>-<label>.tfstate` files with their
// matching `.json` manifest are candidates: locks, latest.json, index.json,
// teardown directories, restore files and stray files are left untouched.
func PruneBackups(dir string, retention Retention, now time.Time, keepBase string) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, exitcode.AWSf("read backup directory %s: %v", dir, err)
	}
	candidates := backupCandidates(entries)
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].ts.Equal(candidates[j].ts) {
			return candidates[i].ts.After(candidates[j].ts)
		}
		return candidates[i].base > candidates[j].base
	})
	cutoff := now.Add(-time.Duration(retention.MaxAgeDays) * 24 * time.Hour)
	pruned := 0
	for index, candidate := range candidates {
		if candidate.base == keepBase {
			continue
		}
		if keepBackup(candidate.ts, index, retention, cutoff) {
			continue
		}
		if err := removeBackupPair(dir, candidate.base); err != nil {
			return pruned, err
		}
		pruned++
	}
	return pruned, nil
}

// keepBackup reports whether a candidate is within either retention bound.
func keepBackup(ts time.Time, index int, retention Retention, cutoff time.Time) bool {
	if retention.KeepLast > 0 && index < retention.KeepLast {
		return true
	}
	return retention.MaxAgeDays > 0 && ts.After(cutoff)
}

// backupCandidates collects the regular .tfstate files that match the backup
// naming pattern and have their .json manifest pair present.
func backupCandidates(entries []os.DirEntry) []backupCandidate {
	names := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			names[entry.Name()] = true
		}
	}
	candidates := make([]backupCandidate, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), stateSuffix) {
			continue
		}
		base := strings.TrimSuffix(entry.Name(), stateSuffix)
		if !names[base+manifestExt] {
			continue
		}
		ts, ok := backupFilenameTime(base)
		if !ok {
			continue
		}
		candidates = append(candidates, backupCandidate{base: base, ts: ts})
	}
	return candidates
}

// backupFilenameTime parses the leading compact UTC timestamp of a backup base.
func backupFilenameTime(base string) (time.Time, bool) {
	timestamp, label, found := strings.Cut(base, "-")
	if !found || label == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(backupLayout, timestamp)
	if err != nil {
		return time.Time{}, false
	}
	return parsed.UTC(), true
}

// removeBackupPair removes the .tfstate file and its matching .json manifest.
func removeBackupPair(dir, base string) error {
	for _, suffix := range []string{stateSuffix, manifestExt} {
		path := filepath.Join(dir, base+suffix)
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return exitcode.AWSf("prune backup %s: %v", path, err)
		}
	}
	return nil
}
