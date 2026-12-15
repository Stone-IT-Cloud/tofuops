package docscheck

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/cli"
)

const commandsDoc = "docs/user/commands.md"

// rawInvocation is one tofuops command line inside a fenced README block.
type rawInvocation struct {
	line int
	args []string
}

func readmeInvocations(content string) []rawInvocation {
	var out []rawInvocation
	fenced := false
	for i, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			fenced = !fenced
			continue
		}
		if !fenced {
			continue
		}
		if args := invocationArgs(trimmed); len(args) > 0 {
			out = append(out, rawInvocation{line: i + 1, args: args})
		}
	}
	return out
}

// invocationArgs returns the tokens after tofuops, or nil when the line is not
// a tofuops invocation.
func invocationArgs(line string) []string {
	if cut := strings.Index(line, " #"); cut >= 0 {
		line = line[:cut]
	}
	fields := strings.Fields(line)
	for len(fields) > 0 && strings.Contains(fields[0], "=") && !strings.HasPrefix(fields[0], "-") {
		fields = fields[1:]
	}
	if len(fields) < 2 || fields[0] != "tofuops" || strings.HasPrefix(fields[1], "-") {
		return nil
	}
	return fields[1:]
}

// validateInvocation checks one README command line against the CLI registry.
func validateInvocation(inv rawInvocation) error {
	name := inv.args[0]
	rest := inv.args[1:]
	if subs := cli.Subcommands(name); len(subs) > 0 {
		if len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
			return fmt.Errorf("README line %d: %s needs a subcommand", inv.line, name)
		}
		name = name + " " + rest[0]
		rest = rest[1:]
	}
	known := cli.FlagNames(name)
	if known == nil {
		return fmt.Errorf("README line %d: unknown command %q", inv.line, name)
	}
	for _, token := range rest {
		if token == "--" {
			break
		}
		if !strings.HasPrefix(token, "-") || token == "-" {
			continue
		}
		flagName, _, _ := strings.Cut(strings.TrimLeft(token, "-"), "=")
		if flagName == "help" || flagName == "h" {
			continue
		}
		if !slices.Contains(known, flagName) {
			return fmt.Errorf("README line %d: unknown flag --%s for %s", inv.line, flagName, name)
		}
	}
	return nil
}

// checkReadmeCommands requires every fenced tofuops invocation of README.md to
// name a registered command and only registered flags.
func checkReadmeCommands(root string) error {
	content, err := readDoc(root, "README.md")
	if err != nil {
		return err
	}
	var errs []error
	for _, inv := range readmeInvocations(content) {
		if err := validateInvocation(inv); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// cliLeaf is one executable command and its sorted flag names.
type cliLeaf struct {
	name  string
	flags []string
}

// cliLeaves returns every executable command of the CLI, expanding groups.
func cliLeaves() []cliLeaf {
	var leaves []cliLeaf
	for _, top := range cli.Commands() {
		subs := cli.Subcommands(top)
		if len(subs) == 0 {
			leaves = append(leaves, cliLeaf{name: top, flags: cli.FlagNames(top)})
			continue
		}
		for _, sub := range subs {
			name := top + " " + sub
			leaves = append(leaves, cliLeaf{name: name, flags: cli.FlagNames(name)})
		}
	}
	return leaves
}

// checkCommandsDoc requires a section and every flag for every CLI leaf.
func checkCommandsDoc(root string) error {
	doc, err := readDoc(root, commandsDoc)
	if err != nil {
		return err
	}
	var errs []error
	for _, leaf := range cliLeaves() {
		if !strings.Contains(doc, "## "+leaf.name+"\n") {
			errs = append(errs, fmt.Errorf("%s has no %q section", commandsDoc, "## "+leaf.name))
		}
		for _, flag := range leaf.flags {
			if !strings.Contains(doc, "--"+flag) {
				errs = append(errs, fmt.Errorf("%s does not document --%s of %s", commandsDoc, flag, leaf.name))
			}
		}
	}
	return errors.Join(errs...)
}

// codeEnvVarPattern matches every environment variable name the binary reads.
var codeEnvVarPattern = regexp.MustCompile(`\b(?:TOFUOPS_[A-Z0-9_]+|TOFU_TFVARS_FILE|GITHUB_TOKEN|GH_TOKEN|GITHUB_API_URL)\b`)

// codeReferencedEnvVars collects the environment variables referenced by the
// non-test Go sources and the repository workflows.
func codeReferencedEnvVars(root string) ([]string, error) {
	seen := map[string]bool{}
	for _, dir := range []string{"internal", "cmd"} {
		if err := scanGoEnvVars(filepath.Join(root, dir), seen); err != nil {
			return nil, err
		}
	}
	if err := scanWorkflowEnvVars(root, seen); err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(seen)), nil
}

func scanGoEnvVars(dir string, seen map[string]bool) error {
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(path) //nolint:gosec // repository source file under the test root.
		if err != nil {
			return err
		}
		for _, name := range codeEnvVarPattern.FindAllString(string(data), -1) {
			seen[name] = true
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("scan %s: %w", dir, err)
	}
	return nil
}

func scanWorkflowEnvVars(root string, seen map[string]bool) error {
	paths, err := filepath.Glob(filepath.Join(root, ".github", "workflows", "*.yml"))
	if err != nil {
		return fmt.Errorf("glob workflows: %w", err)
	}
	for _, path := range paths {
		data, err := os.ReadFile(path) //nolint:gosec // repository workflow under the test root.
		if err != nil {
			return err
		}
		if strings.Contains(string(data), "GEMINI_API_KEY") {
			seen["GEMINI_API_KEY"] = true
		}
	}
	return nil
}

// checkEnvVarsDocumented requires every named environment variable to appear
// in docs/user/commands.md.
func checkEnvVarsDocumented(root string, names []string) error {
	doc, err := readDoc(root, commandsDoc)
	if err != nil {
		return err
	}
	var errs []error
	for _, name := range names {
		if !strings.Contains(doc, name) {
			errs = append(errs, fmt.Errorf("%s does not document environment variable %s", commandsDoc, name))
		}
	}
	return errors.Join(errs...)
}

func TestReadmeFencedCommandsExistInTheCLI(t *testing.T) {
	mustPass(t, checkReadmeCommands(repoRoot(t)))
}

func TestReadmeDriftFailsOnAnUnknownCommandOrFlag(t *testing.T) {
	root := repoRoot(t)
	readme := readRepo(t, root, "README.md")
	badCommand := replaceOnce(t, readme, "tofuops setup", "tofuops setpu")
	assertDrift(t, checkReadmeCommands, "README.md", badCommand, "unknown command")
	badFlag := replaceOnce(t, readme, "setup --config", "setup --confg")
	assertDrift(t, checkReadmeCommands, "README.md", badFlag, "unknown flag --confg")
}

func TestCommandsDocCoversEverySubcommandAndFlag(t *testing.T) {
	mustPass(t, checkCommandsDoc(repoRoot(t)))
}

func TestCommandsDocDriftFailsOnAMissingFlagOrSection(t *testing.T) {
	root := repoRoot(t)
	doc := readRepo(t, root, commandsDoc)
	missingFlag := strings.ReplaceAll(doc, "--markdown", "--removed")
	if missingFlag == doc {
		t.Fatal("fixture mutation did not remove --markdown")
	}
	assertDrift(t, checkCommandsDoc, commandsDoc, missingFlag, "--markdown")
	missingSection := replaceOnce(t, doc, "## version\n", "## ver\n")
	assertDrift(t, checkCommandsDoc, commandsDoc, missingSection, "## version")
}

func TestCommandsDocCoversEveryReferencedEnvironmentVariable(t *testing.T) {
	root := repoRoot(t)
	names, err := codeReferencedEnvVars(root)
	if err != nil {
		t.Fatalf("collect environment variables: %v", err)
	}
	for _, want := range []string{"TOFUOPS_ENV", "TOFU_TFVARS_FILE", "TOFUOPS_ALLOW_DESTROY", "TOFUOPS_AUDIT_LOG", "TOFUOPS_BACKUP_DIR", "GITHUB_TOKEN", "GH_TOKEN", "GITHUB_API_URL", "GEMINI_API_KEY"} {
		if !slices.Contains(names, want) {
			t.Fatalf("codeReferencedEnvVars() = %v, want it to include %s", names, want)
		}
	}
	mustPass(t, checkEnvVarsDocumented(root, names))
}

func TestCommandsDocDriftFailsOnAMissingEnvironmentVariable(t *testing.T) {
	root := repoRoot(t)
	names, err := codeReferencedEnvVars(root)
	if err != nil {
		t.Fatalf("collect environment variables: %v", err)
	}
	doc := readRepo(t, root, commandsDoc)
	mutated := strings.ReplaceAll(doc, "TOFUOPS_BACKUP_DIR", "TOFUOPS_BACKUPS")
	fixture := writeTree(t, map[string]string{commandsDoc: mutated})
	requireErrorContaining(t, checkEnvVarsDocumented(fixture, names), "TOFUOPS_BACKUP_DIR")
}
