package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/audit"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/backend"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/state"
)

// teardownCommandName is the name teardown records in the audit log.
const teardownCommandName = "teardown"

// teardownClients are the AWS ports a teardown needs: STS for the account
// guard and bucket for the backup and delete calls. It carries no IAM or KMS
// port at all.
type teardownClients interface {
	STS() awsapi.STSAPI
	Bucket() awsapi.BucketAPI
}

// newTeardownClients builds the AWS ports of a teardown run. Tests replace it
// with the in-memory fakes so no test resolves real AWS credentials.
var newTeardownClients = func(ctx context.Context, region string) (teardownClients, error) {
	return awsapi.New(ctx, region)
}

// teardownDocument is the JSON document printed by "teardown --json".
type teardownDocument struct {
	SchemaVersion        int    `json:"schema_version"`
	Bucket               string `json:"bucket"`
	BackupPath           string `json:"backup_path"`
	VersionsDeleted      int    `json:"versions_deleted"`
	DeleteMarkersDeleted int    `json:"delete_markers_deleted"`
	BucketDeleted        bool   `json:"bucket_deleted"`
	DryRun               bool   `json:"dry_run"`
}

func teardownCommand() Command {
	return Command{
		Name:        teardownCommandName,
		Description: "back up every state version and then delete the state bucket behind approval",
		NewFlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet(teardownCommandName, flag.ContinueOnError)
			fs.String("config", "", "path to tofuops.yaml; defaults to <repo>/tofuops.yaml")
			fs.String("confirm", "", "confirm the teardown with the exact state bucket name")
			fs.Bool("dry-run", false, "list versions and print the counts and backup path, deleting nothing")
			fs.Bool("json", false, "emit one JSON document instead of text")
			return fs
		},
		Run: runTeardown,
	}
}

func runTeardown(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer) error {
	writer, err := commandAuditWriter(fs, stdout, stderr)
	if err != nil {
		return err
	}
	start := time.Now()
	record := audit.Record{Command: teardownCommandName}
	runErr := executeTeardown(ctx, fs, stdout, stderr, &record)
	return finishStateAudit(writer, record, start, runErr)
}

// executeTeardown validates the confirmation before any AWS call, checks the
// account, runs the state teardown and reports the result.
func executeTeardown(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer, record *audit.Record) error {
	configPath := resolveConfigPath(fs)
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	record.Project = cfg.Project
	record.Bucket = cfg.Bucket()
	record.Region = cfg.Region
	confirm := flagString(fs, "confirm")
	if confirm != "" && confirm != cfg.Bucket() {
		return exitcode.Usagef("--confirm=%q does not equal the state bucket %q", confirm, cfg.Bucket())
	}
	approval := teardownApproval(fs, cfg, stdout, stderr, confirm)
	if !approval.Interactive {
		if approvalErr := state.Require(approval); approvalErr != nil {
			return approvalErr
		}
	}
	clients, err := newTeardownClients(ctx, cfg.Region)
	if err != nil {
		return err
	}
	if _, accountErr := backend.CheckAccount(ctx, cfg, backend.Ports{STS: clients.STS()}); accountErr != nil {
		return accountErr
	}
	result, err := state.Teardown(ctx, clients.Bucket(), cfg, state.TeardownOptions{
		DryRun:   boolFlag(fs, "dry-run"),
		Approval: approval,
		Stderr:   stderr,
	})
	if err != nil {
		return err
	}
	if err := reportTeardown(stdout, fs, cfg.Bucket(), result, boolFlag(fs, "dry-run")); err != nil {
		return err
	}
	writef(stderr, "note: IAM roles and KMS keys are not deleted by teardown\n")
	return nil
}

// teardownApproval builds the approval contract whose resource is the exact
// state bucket name.
func teardownApproval(fs *flag.FlagSet, cfg *config.Config, stdout, stderr io.Writer, confirm string) state.Approval {
	bucket := cfg.Bucket()
	interactive := stdinIsTerminal()
	return state.Approval{
		Resource:    bucket,
		Prompt:      fmt.Sprintf("Type %q to confirm deleting the state bucket: ", bucket),
		Stdin:       os.Stdin,
		Stdout:      approvalWriter(fs, stdout, stderr, interactive),
		Interactive: interactive,
		Confirmed:   confirm == bucket,
	}
}

// reportTeardown prints the text summary or the single JSON document.
func reportTeardown(stdout io.Writer, fs *flag.FlagSet, bucket string, result state.TeardownResult, dryRun bool) error {
	if boolFlag(fs, "json") {
		doc := teardownDocument{
			SchemaVersion:        1,
			Bucket:               bucket,
			BackupPath:           result.BackupPath,
			VersionsDeleted:      result.VersionsDeleted,
			DeleteMarkersDeleted: result.DeleteMarkersDeleted,
			BucketDeleted:        result.BucketDeleted,
			DryRun:               dryRun,
		}
		if err := json.NewEncoder(stdout).Encode(doc); err != nil {
			return exitcode.AWSf("write the teardown document: %v", err)
		}
		return nil
	}
	switch {
	case dryRun:
		writef(stdout, "dry-run %s: would delete %d versions and %d delete markers (backup %s)\n",
			bucket, result.VersionsDeleted, result.DeleteMarkersDeleted, result.BackupPath)
	case !result.BucketDeleted:
		writef(stdout, "bucket %s does not exist; nothing deleted (backup %s)\n", bucket, result.BackupPath)
	default:
		writef(stdout, "deleted bucket %s: %d versions, %d delete markers (backup %s)\n",
			bucket, result.VersionsDeleted, result.DeleteMarkersDeleted, result.BackupPath)
	}
	return nil
}
