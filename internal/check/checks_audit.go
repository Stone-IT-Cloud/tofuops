package check

import (
	"context"

	"github.com/Stone-IT-Cloud/tofuops/internal/audit"
)

// checkAuditWritable probes the audit log path before writing any record.
func checkAuditWritable(_ context.Context, env *Env, check Check) *Finding {
	_ = env
	writer, err := audit.NewWriter("")
	if err != nil {
		return failure(check, "audit-log", err.Error(), "audit log path writable")
	}
	if probeErr := writer.Probe(); probeErr != nil {
		return failure(check, writer.Path, probeErr.Error(), "audit log path writable")
	}
	return nil
}
