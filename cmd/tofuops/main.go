// Command tofuops provisions, verifies and safely runs an OpenTofu S3 state
// backend on AWS.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/Stone-IT-Cloud/tofuops/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}
