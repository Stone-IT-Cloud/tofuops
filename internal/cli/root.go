// Package cli implements the tofuops command line interface: the subcommand
// registry, flag parsing, help output and the mapping from errors to process
// exit codes.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

const (
	programName  = "tofuops"
	helpFlagName = "help"
	helpFlagLong = "--help"
	helpFlagH    = "--h"
	helpFlagS    = "-h"
)

// Command is one tofuops subcommand. Each command owns its own flag set.
type Command struct {
	// Name is the subcommand name used on the command line.
	Name string
	// Description is the one-line summary shown by help.
	Description string
	// Subcommands groups commands under this name, as "env scaffold" does.
	Subcommands map[string]Command
	// NewFlagSet returns a fresh flag set holding the command's flags.
	NewFlagSet func() *flag.FlagSet
	// Run executes the command. The returned error decides the exit code: an
	// exitcode.Error keeps its code, any other error maps to exitcode.Usage.
	Run func(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer) error
}

// registry maps subcommand names to their implementation.
type registry map[string]Command

// commandRegistry returns a fresh registry holding every registered command.
func commandRegistry() registry {
	return registry{
		"version":   versionCommand(),
		"check":     checkCommand(),
		"import":    importCommand(),
		"precommit": precommitCommand(),
		"setup":     setupCommand(),
		"env":       envCommand(),
		"secrets":   secretsCommand(),
		"state":     stateCommand(),
		"lock":      lockCommand(),
		"teardown":  teardownCommand(),
		"run":       runCommandGroup(),
	}
}

// Commands returns the sorted names of every registered subcommand.
func Commands() []string {
	return slices.Sorted(maps.Keys(commandRegistry()))
}

// Subcommands returns the sorted names of the subcommands of a command group,
// or nil when name is not a group.
func Subcommands(name string) []string {
	cmd, ok := commandRegistry()[name]
	if !ok || len(cmd.Subcommands) == 0 {
		return nil
	}
	return slices.Sorted(maps.Keys(cmd.Subcommands))
}

// FlagNames returns the sorted flag names of a registered subcommand, written
// as "<command>" or "<group> <subcommand>", or nil when it does not exist.
func FlagNames(name string) []string {
	table := commandRegistry()
	if group, sub, nested := strings.Cut(name, " "); nested {
		cmd, ok := table[group]
		if !ok {
			return nil
		}
		subCommand, ok := cmd.Subcommands[sub]
		if !ok || subCommand.NewFlagSet == nil {
			return nil
		}
		return sortedFlagNames(subCommand)
	}
	cmd, ok := table[name]
	if !ok || cmd.NewFlagSet == nil {
		return nil
	}
	return sortedFlagNames(cmd)
}

// sortedFlagNames returns the sorted flag names of one command.
func sortedFlagNames(cmd Command) []string {
	var names []string
	cmd.NewFlagSet().VisitAll(func(f *flag.Flag) { names = append(names, f.Name) })
	slices.Sort(names)
	return names
}

// Run dispatches args to a subcommand and returns the process exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return commandRegistry().run(ctx, args, stdout, stderr)
}

func (r registry) run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		writeUsage(stderr, r)
		return exitcode.Usage
	}
	name := args[0]
	if name == "-h" || name == "--help" {
		writeHelp(stdout, r)
		return exitcode.OK
	}
	cmd, ok := r[name]
	if !ok {
		writef(stderr, "unknown command %q\n", name)
		writeUsage(stderr, r)
		return exitcode.Usage
	}
	return runCommand(ctx, cmd, args[1:], stdout, stderr)
}

func runCommand(ctx context.Context, cmd Command, args []string, stdout, stderr io.Writer) int {
	if len(cmd.Subcommands) > 0 {
		return runGroup(ctx, cmd, args, stdout, stderr)
	}
	fs := cmd.NewFlagSet()
	if fs.Lookup(helpFlagName) == nil {
		fs.Bool(helpFlagName, false, "print this help and exit")
	}
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	wantsJSON := jsonRequested(fs, args)
	if err := fs.Parse(normalizeHelp(args)); err != nil {
		writef(stderr, "%s: %v\n", programName, err)
		writeCommandHelp(stderr, cmd)
		if wantsJSON {
			writeJSONError(stdout, err.Error())
		}
		return exitcode.Usage
	}
	if boolFlag(fs, helpFlagName) {
		writeCommandHelp(stdout, cmd)
		return exitcode.OK
	}
	if err := cmd.Run(ctx, fs, stdout, stderr); err != nil {
		// The parsed flag wins over the raw scan: --json --json=false is text.
		return reportError(stdout, stderr, boolFlag(fs, "json"), err)
	}
	return exitcode.OK
}

// runGroup dispatches the first argument to one of a command's subcommands.
func runGroup(ctx context.Context, cmd Command, args []string, stdout, stderr io.Writer) int {
	names := slices.Sorted(maps.Keys(cmd.Subcommands))
	if len(args) == 0 {
		writef(stderr, "%s %s needs a subcommand\n", programName, cmd.Name)
		writeGroupUsage(stderr, cmd, names)
		return exitcode.Usage
	}
	if name := args[0]; name == helpFlagS || name == helpFlagLong || name == helpFlagH {
		writef(stdout, "%s %s: %s\n\n", programName, cmd.Name, cmd.Description)
		writeGroupUsage(stdout, cmd, names)
		return exitcode.OK
	}
	sub, ok := cmd.Subcommands[args[0]]
	if !ok {
		writef(stderr, "%s %s: unknown command %q\n", programName, cmd.Name, args[0])
		writeGroupUsage(stderr, cmd, names)
		return exitcode.Usage
	}
	return runCommand(ctx, sub, args[1:], stdout, stderr)
}

func writeGroupUsage(w io.Writer, cmd Command, names []string) {
	writef(w, "Usage:\n  %s %s <command> [flags]\n\nCommands:\n", programName, cmd.Name)
	for _, name := range names {
		writef(w, "  %-*s  %s\n", len(cmd.Name), name, cmd.Subcommands[name].Description)
	}
}

// reportError prints the failure unless it is a silent exit and returns the
// process exit code it maps to. Under --json the failure is also reported as
// one JSON document on stdout, so scripts always parse a single document.
func reportError(stdout, stderr io.Writer, jsonMode bool, err error) int {
	var coded *exitcode.Error
	if errors.As(err, &coded) && coded.Err == nil {
		return coded.Code
	}
	if jsonMode {
		writeJSONError(stdout, err.Error())
	}
	writef(stderr, "%s: %v\n", programName, err)
	if coded != nil {
		return coded.Code
	}
	return exitcode.Usage
}

// normalizeHelp rewrites the short -h flag into --help so it parses like any
// other flag and an unknown flag typed next to it is still reported.
func normalizeHelp(args []string) []string {
	out := make([]string, 0, len(args))
	for i, arg := range args {
		if arg == "--" {
			out = append(out, args[i:]...)
			break
		}
		if arg == helpFlagS || arg == helpFlagH {
			arg = helpFlagLong
		}
		out = append(out, arg)
	}
	return out
}

// jsonRequested reports whether the arguments ask for JSON output. It runs on
// the raw argument list so a flag error can still emit the JSON error document,
// and it reads the last explicit value with Go boolean spellings.
func jsonRequested(fs *flag.FlagSet, args []string) bool {
	if fs.Lookup("json") == nil {
		return false
	}
	requested := false
	for _, arg := range args {
		if arg == "--" {
			break
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if name != "json" || !strings.HasPrefix(arg, "-") {
			continue
		}
		if !hasValue {
			requested = true
			continue
		}
		if parsed, parseErr := strconv.ParseBool(value); parseErr == nil {
			requested = parsed
		}
	}
	return requested
}

// jsonErrorDocument is the JSON document printed under --json when a command
// fails before it produces its normal output.
type jsonErrorDocument struct {
	SchemaVersion int    `json:"schema_version"`
	Error         string `json:"error"`
}

func writeJSONError(w io.Writer, message string) {
	_ = json.NewEncoder(w).Encode(jsonErrorDocument{SchemaVersion: 1, Error: message})
}

func writeHelp(w io.Writer, r registry) {
	writef(w, "%s provisions, verifies and safely runs an OpenTofu S3 state backend on AWS.\n\n", programName)
	writeUsage(w, r)
}

func writeUsage(w io.Writer, r registry) {
	writef(w, "Usage:\n  %s <command> [flags]\n\n", programName)
	writeCommandList(w, r)
	writef(w, "\nRun '%s <command> --help' for the flags of a command.\n", programName)
}

func writeCommandList(w io.Writer, r registry) {
	names := slices.Sorted(maps.Keys(r))
	width := 0
	for _, name := range names {
		width = max(width, len(name))
	}
	writef(w, "Commands:\n")
	for _, name := range names {
		writef(w, "  %-*s  %s\n", width, name, r[name].Description)
	}
}

func writeCommandHelp(w io.Writer, cmd Command) {
	writef(w, "Usage:\n  %s %s [flags]\n\n%s\n\nFlags:\n", programName, cmd.Name, cmd.Description)
	fs := cmd.NewFlagSet()
	fs.SetOutput(w)
	fs.PrintDefaults()
}

// writef writes formatted text to w. The writers here are stdout, stderr and
// the flag set output, where a write failure cannot be acted upon.
func writef(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}

// boolFlag reports the parsed value of the named boolean flag.
func boolFlag(fs *flag.FlagSet, name string) bool {
	f := fs.Lookup(name)
	if f == nil {
		return false
	}
	v, err := strconv.ParseBool(f.Value.String())
	return err == nil && v
}
