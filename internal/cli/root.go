// Package cli implements the tofuops command line interface: the subcommand
// registry, flag parsing, help output and the mapping from errors to process
// exit codes.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

const programName = "tofuops"

// Command is one tofuops subcommand. Each command owns its own flag set.
type Command struct {
	// Name is the subcommand name used on the command line.
	Name string
	// Description is the one-line summary shown by help.
	Description string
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
		"version": versionCommand(),
	}
}

// Commands returns the sorted names of every registered subcommand.
func Commands() []string {
	return slices.Sorted(maps.Keys(commandRegistry()))
}

// FlagNames returns the sorted flag names of a registered subcommand, or nil
// when the subcommand does not exist.
func FlagNames(name string) []string {
	cmd, ok := commandRegistry()[name]
	if !ok {
		return nil
	}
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
	fs := cmd.NewFlagSet()
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			writeCommandHelp(stdout, cmd)
			return exitcode.OK
		}
		writef(stderr, "%s: %v\n", programName, err)
		writeCommandHelp(stderr, cmd)
		return exitcode.Usage
	}
	if err := cmd.Run(ctx, fs, stdout, stderr); err != nil {
		return reportError(stderr, err)
	}
	return exitcode.OK
}

// reportError prints the failure unless it is a silent exit and returns the
// process exit code it maps to.
func reportError(stderr io.Writer, err error) int {
	var coded *exitcode.Error
	if errors.As(err, &coded) {
		if coded.Err != nil {
			writef(stderr, "%s: %v\n", programName, err)
		}
		return coded.Code
	}
	writef(stderr, "%s: %v\n", programName, err)
	return exitcode.Usage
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
