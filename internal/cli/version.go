package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// Build information, overridden at link time with
// -X github.com/Stone-IT-Cloud/tofuops/internal/cli.version=...
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

const licenseName = "MIT"

// versionDocument is the JSON document printed by "tofuops version --json".
type versionDocument struct {
	SchemaVersion int    `json:"schema_version"`
	Version       string `json:"version"`
	Commit        string `json:"commit"`
	Date          string `json:"date"`
	License       string `json:"license"`
}

func versionCommand() Command {
	return Command{
		Name:        "version",
		Description: "print version, commit and build date",
		NewFlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet("version", flag.ContinueOnError)
			fs.Bool("json", false, "emit one JSON document instead of text")
			return fs
		},
		Run: runVersion,
	}
}

func runVersion(_ context.Context, fs *flag.FlagSet, stdout, _ io.Writer) error {
	if fs.NArg() > 0 {
		return exitcode.Usagef("version takes no arguments, got %q", fs.Arg(0))
	}
	if boolFlag(fs, "json") {
		doc := versionDocument{
			SchemaVersion: 1,
			Version:       version,
			Commit:        commit,
			Date:          date,
			License:       licenseName,
		}
		if err := json.NewEncoder(stdout).Encode(doc); err != nil {
			return exitcode.AWSf("write version document: %v", err)
		}
		return nil
	}
	if _, err := fmt.Fprintf(stdout, "%s %s (commit %s, built %s) — %s License\n", programName, version, commit, date, licenseName); err != nil {
		return exitcode.AWSf("write version output: %v", err)
	}
	return nil
}
