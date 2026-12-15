package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/audit"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/state"
)

// lockStatusDocument is the JSON document printed by "lock status --json".
type lockStatusDocument struct {
	SchemaVersion int    `json:"schema_version"`
	Env           string `json:"env"`
	Present       bool   `json:"present"`
	Holder        string `json:"holder"`
	Since         string `json:"since"`
	AgeSeconds    int64  `json:"age_seconds"`
	Stale         bool   `json:"stale"`
	Body          string `json:"body"`
}

// lockReleaseDocument is the JSON document printed by "lock release --json".
type lockReleaseDocument struct {
	SchemaVersion  int    `json:"schema_version"`
	Env            string `json:"env"`
	Released       bool   `json:"released"`
	LockBackupPath string `json:"lock_backup_path"`
	Holder         string `json:"holder"`
}

func lockCommand() Command {
	return Command{
		Name:        "lock",
		Description: "inspect or release the S3 state lock object of an environment",
		Subcommands: map[string]Command{
			"status":  lockStatusCommand(),
			"release": lockReleaseCommand(),
		},
	}
}

func lockStatusCommand() Command {
	return Command{
		Name:        "status",
		Description: "report whether a state lock is held, by whom and whether it is stale",
		NewFlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet("lock status", flag.ContinueOnError)
			fs.String("env", "", "environment name (required)")
			fs.String("config", "", "path to tofuops.yaml; defaults to tofuops.yaml")
			fs.Bool("json", false, "emit one JSON document instead of text")
			return fs
		},
		Run: runLockStatus,
	}
}

func lockReleaseCommand() Command {
	return Command{
		Name:        "release",
		Description: "back up and delete the S3 state lock object of an environment",
		NewFlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet("lock release", flag.ContinueOnError)
			fs.String("env", "", "environment name (required)")
			fs.String("config", "", "path to tofuops.yaml; defaults to tofuops.yaml")
			fs.String("confirm", "", "confirm with the environment name")
			fs.Bool("json", false, "emit one JSON document instead of text")
			return fs
		},
		Run: runLockRelease,
	}
}

func runLockStatus(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer) error {
	writer, err := commandAuditWriter(fs, stdout, stderr)
	if err != nil {
		return err
	}
	start := time.Now()
	record := audit.Record{Command: "lock status"}
	runErr := executeLockStatus(ctx, fs, stdout, &record)
	return finishStateAudit(writer, record, start, runErr)
}

func runLockRelease(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer) error {
	writer, err := commandAuditWriter(fs, stdout, stderr)
	if err != nil {
		return err
	}
	start := time.Now()
	record := audit.Record{Command: "lock release"}
	runErr := executeLockRelease(ctx, fs, stdout, stderr, &record)
	return finishStateAudit(writer, record, start, runErr)
}

// executeLockStatus reads the lock and prints the report. It is read-only.
func executeLockStatus(ctx context.Context, fs *flag.FlagSet, stdout io.Writer, record *audit.Record) error {
	cfg, env, err := loadStateConfig(fs, "lock status")
	if err != nil {
		return err
	}
	fillStateAuditRecord(record, cfg, env)
	api, err := newBucketAPI(ctx, cfg.Region)
	if err != nil {
		return err
	}
	status, err := state.Status(ctx, api, cfg.Bucket(), cfg.StateKey(env))
	if err != nil {
		return err
	}
	return reportLockStatus(stdout, fs, env, status)
}

// executeLockRelease validates the approval before building the client, backs
// up and deletes the lock, then prints the release report.
func executeLockRelease(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer, record *audit.Record) error {
	cfg, env, err := loadStateConfig(fs, "lock release")
	if err != nil {
		return err
	}
	fillStateAuditRecord(record, cfg, env)
	interactive := stdinIsTerminal()
	approval := state.Approval{
		Resource:    env,
		Prompt:      fmt.Sprintf("Type %q to confirm releasing the lock of %s: ", env, cfg.StateKey(env)),
		Stdin:       os.Stdin,
		Stdout:      approvalWriter(fs, stdout, stderr, interactive),
		Interactive: interactive,
		Confirmed:   flagString(fs, "confirm") == env,
	}
	if !interactive {
		if approvalErr := state.Require(approval); approvalErr != nil {
			return approvalErr
		}
	}
	api, err := newBucketAPI(ctx, cfg.Region)
	if err != nil {
		return err
	}
	backupPath, err := state.Release(ctx, api, cfg.Bucket(), cfg.StateKey(env), env, cfg.Project, approval)
	if err != nil {
		return err
	}
	return reportLockRelease(stdout, fs, env, backupPath)
}

// reportLockStatus prints the text report plus the lock body, or the single
// JSON document.
func reportLockStatus(stdout io.Writer, fs *flag.FlagSet, env string, status state.LockStatus) error {
	since := ""
	if !status.Since.IsZero() {
		since = status.Since.UTC().Format(time.RFC3339)
	}
	if boolFlag(fs, "json") {
		doc := lockStatusDocument{
			SchemaVersion: 1,
			Env:           env,
			Present:       status.Present,
			Holder:        status.Holder,
			Since:         since,
			AgeSeconds:    int64(status.Age / time.Second),
			Stale:         status.Stale,
			Body:          status.Body,
		}
		if err := json.NewEncoder(stdout).Encode(doc); err != nil {
			return exitcode.AWSf("write the lock status document: %v", err)
		}
		return nil
	}
	if !status.Present {
		writef(stdout, "no lock\n")
		return nil
	}
	displaySince := since
	if displaySince == "" {
		displaySince = "unknown"
	}
	writef(stdout, "lock held since %s (%s) by %s\n", displaySince, status.Age.Round(time.Second), status.Holder)
	if status.Body != "" {
		writef(stdout, "%s", status.Body)
		if !strings.HasSuffix(status.Body, "\n") {
			writef(stdout, "\n")
		}
	}
	return nil
}

// reportLockRelease prints the release line, or the single JSON document. The
// lock body was already printed by state.Release in text mode.
func reportLockRelease(stdout io.Writer, fs *flag.FlagSet, env, backupPath string) error {
	holder := lockBackupHolder(backupPath)
	if boolFlag(fs, "json") {
		doc := lockReleaseDocument{
			SchemaVersion:  1,
			Env:            env,
			Released:       true,
			LockBackupPath: backupPath,
			Holder:         holder,
		}
		if err := json.NewEncoder(stdout).Encode(doc); err != nil {
			return exitcode.AWSf("write the lock release document: %v", err)
		}
		return nil
	}
	if holder != "" {
		writef(stdout, "released lock held by %s (backup %s)\n", holder, backupPath)
		return nil
	}
	writef(stdout, "released lock (backup %s)\n", backupPath)
	return nil
}

// lockBackupHolder reads the holder from the lock backup just written; a read
// failure leaves the holder empty instead of failing a completed release.
func lockBackupHolder(backupPath string) string {
	backup, err := state.ReadLockBackup(backupPath)
	if err != nil {
		return ""
	}
	return backup.Holder
}
