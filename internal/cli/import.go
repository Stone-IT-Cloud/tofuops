package cli

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/hclrepo"
	"github.com/Stone-IT-Cloud/tofuops/internal/importer"
)

// importClients are the AWS ports an import command reads. *awsapi.Clients
// satisfies it, so the commands depend on the ports only.
type importClients interface {
	Bucket() awsapi.BucketAPI
	KMS() awsapi.KMSAPI
	IAM() awsapi.IAMAPI
	Dynamo() awsapi.DynamoAPI
	SSM() awsapi.SSMAPI
	SecretsManager() awsapi.SecretsManagerAPI
	Discovery() awsapi.DiscoveryAPI
}

// newImportClients builds the read-only AWS ports of an import run. Tests
// replace it with the in-memory fakes so no test resolves real credentials.
var newImportClients = func(ctx context.Context, region string) (importClients, error) {
	return awsapi.New(ctx, region)
}

// importGenerateDocument is the JSON document printed by
// "import generate --json".
type importGenerateDocument struct {
	SchemaVersion int    `json:"schema_version"`
	Blocks        int    `json:"blocks"`
	ReviewBlocks  int    `json:"review_blocks"`
	WrittenPath   string `json:"written_path"`
	DryRun        bool   `json:"dry_run"`
}

// importCommand groups the read-only import audit and the import-block
// generator.
func importCommand() Command {
	return Command{
		Name:        "import",
		Description: "audit live AWS resources against HCL and generate import blocks",
		Subcommands: map[string]Command{
			"audit":    importAuditCommand(),
			"generate": importGenerateCommand(),
		},
	}
}

// importAuditCommand reports the live resources mapped to HCL addresses.
func importAuditCommand() Command {
	return Command{
		Name:        "import audit",
		Description: "list live resources with confidence, evidence and next actions",
		NewFlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet("import audit", flag.ContinueOnError)
			fs.String("config", "", "path to tofuops.yaml; defaults to <repo>/tofuops.yaml")
			fs.String("repo", ".", "path to the OpenTofu repository")
			fs.String("env", "", "limit the state check to this environment")
			fs.Bool("json", false, "emit one JSON document instead of text")
			return fs
		},
		Run: runImportAudit,
	}
}

// importGenerateCommand renders one import block per matched resource.
func importGenerateCommand() Command {
	return Command{
		Name:        "import generate",
		Description: "render one import block per matched resource, commented when it needs review",
		NewFlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet("import generate", flag.ContinueOnError)
			fs.String("config", "", "path to tofuops.yaml; defaults to <repo>/tofuops.yaml")
			fs.String("repo", ".", "path to the OpenTofu repository")
			fs.String("write", "", "write the blocks to this file instead of stdout")
			fs.Bool("force", false, "overwrite an existing --write file")
			fs.Bool("json", false, "emit one JSON document instead of HCL")
			return fs
		},
		Run: runImportGenerate,
	}
}

// runImportAudit loads the configuration and repository, runs the read-only
// audit and prints the report. A partial discovery prints the report and exits
// with the AWS exit code.
func runImportAudit(ctx context.Context, fs *flag.FlagSet, stdout, _ io.Writer) error {
	cfg, repo, err := loadImportRepo(fs)
	if err != nil {
		return err
	}
	clients, err := newImportClients(ctx, cfg.Region)
	if err != nil {
		return err
	}
	report, err := importer.Audit(ctx, cfg, repo, importPorts(clients), importer.Options{
		Env: strings.TrimSpace(flagString(fs, "env")),
	})
	if err != nil {
		return err
	}
	if err := printImportReport(stdout, boolFlag(fs, "json"), report); err != nil {
		return err
	}
	if report.Partial {
		return &exitcode.Error{Code: exitcode.AWS}
	}
	return nil
}

// runImportGenerate runs the same audit and renders the import blocks. The HCL
// goes to stdout unless --json asks for the document, and a file is only
// written when --write names one.
func runImportGenerate(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer) error {
	cfg, repo, err := loadImportRepo(fs)
	if err != nil {
		return err
	}
	clients, err := newImportClients(ctx, cfg.Region)
	if err != nil {
		return err
	}
	report, err := importer.Audit(ctx, cfg, repo, importPorts(clients), importer.Options{})
	if err != nil {
		return err
	}
	return reportImportBlocks(fs, stdout, stderr, report)
}

// reportImportBlocks writes the rendered blocks and prints either the HCL or
// the JSON document of the generator.
func reportImportBlocks(fs *flag.FlagSet, stdout, stderr io.Writer, report importer.Report) error {
	blocks := importer.RenderBlocks(report)
	writtenPath, err := writeImportBlocks(fs, blocks.Text)
	if err != nil {
		return err
	}
	if boolFlag(fs, "json") {
		document := importGenerateDocument{
			SchemaVersion: 1,
			Blocks:        blocks.Blocks,
			ReviewBlocks:  blocks.ReviewBlocks,
			WrittenPath:   writtenPath,
			DryRun:        writtenPath == "",
		}
		if err := json.NewEncoder(stdout).Encode(document); err != nil {
			return exitcode.AWSf("write the import generate document: %v", err)
		}
		if writtenPath != "" {
			writef(stderr, "wrote %s\n", writtenPath)
		}
	} else if _, err := io.WriteString(stdout, blocks.Text); err != nil {
		return exitcode.AWSf("write the import blocks: %v", err)
	}
	if report.Partial {
		return &exitcode.Error{Code: exitcode.AWS}
	}
	return nil
}

// writeImportBlocks writes the blocks to --write when the flag names a file and
// returns the path, or the empty string when nothing was written.
func writeImportBlocks(fs *flag.FlagSet, content string) (string, error) {
	path := strings.TrimSpace(flagString(fs, "write"))
	if path == "" {
		return "", nil
	}
	if err := importer.WriteBlocks(path, content, boolFlag(fs, "force")); err != nil {
		return "", err
	}
	return path, nil
}

// printImportReport prints the single JSON document or the text report.
func printImportReport(stdout io.Writer, jsonMode bool, report importer.Report) error {
	if jsonMode {
		if err := json.NewEncoder(stdout).Encode(report); err != nil {
			return exitcode.AWSf("write the import audit document: %v", err)
		}
		return nil
	}
	if _, err := io.WriteString(stdout, importer.RenderText(report)); err != nil {
		return exitcode.AWSf("write the import audit report: %v", err)
	}
	return nil
}

// loadImportRepo loads tofuops.yaml and parses the repository it describes.
func loadImportRepo(fs *flag.FlagSet) (*config.Config, *hclrepo.Repo, error) {
	cfg, err := config.Load(resolveConfigPath(fs))
	if err != nil {
		return nil, nil, err
	}
	repoRoot := strings.TrimSpace(flagString(fs, "repo"))
	if repoRoot == "" {
		repoRoot = "."
	}
	repo, err := hclrepo.Load(repoRoot, cfg.Repo.TFDir, cfg.Repo.TFVarsDir)
	if err != nil {
		return nil, nil, err
	}
	return cfg, repo, nil
}

// importPorts wires the AWS clients into the importer ports.
func importPorts(clients importClients) importer.Ports {
	return importer.Ports{
		Discovery: clients.Discovery(),
		Bucket:    clients.Bucket(),
		KMS:       clients.KMS(),
		IAM:       clients.IAM(),
		Dynamo:    clients.Dynamo(),
		SSM:       clients.SSM(),
		Secrets:   clients.SecretsManager(),
	}
}
