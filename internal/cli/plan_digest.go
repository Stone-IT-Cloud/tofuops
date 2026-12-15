package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// planDigestSuffix is appended to the plan path of the streaming-audit plan
// digest sidecar.
const planDigestSuffix = ".sha256.json"

// planDigest is the sidecar written by run plan when the audit log streams, so
// run apply can verify the plan without reading back the audit stream.
type planDigest struct {
	Env        string `json:"env"`
	PlanSHA256 string `json:"plan_sha256"`
}

// planDigestPath returns the sidecar path next to the plan it describes.
func planDigestPath(planPath string) string {
	return planPath + planDigestSuffix
}

// writePlanDigest writes the sidecar of planPath with mode 0600.
func writePlanDigest(planPath, env, hash string) error {
	path := planDigestPath(planPath)
	data, err := json.MarshalIndent(planDigest{Env: env, PlanSHA256: hash}, "", "  ")
	if err != nil {
		return exitcode.AWSf("encode plan digest %s: %v", path, err)
	}
	data = append(data, '\n')
	if writeErr := os.WriteFile(path, data, 0o600); writeErr != nil {
		return exitcode.AWSf("write plan digest %s: %v", path, writeErr)
	}
	return nil
}

// verifyPlanDigest requires the sidecar next to planPath to exist, parse and
// name the same environment and plan hash. Every failure is a usage error that
// tells the operator to re-run run plan.
func verifyPlanDigest(planPath, env, hash string) error {
	path := planDigestPath(planPath)
	data, err := os.ReadFile(path) //nolint:gosec // the sidecar sits next to the plan path the operator chose.
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return exitcode.Usagef("plan %s has no digest sidecar %s for env %s; re-run \"tofuops run plan\"", planPath, path, env)
		}
		return exitcode.Usagef("read plan digest sidecar %s: %v; re-run \"tofuops run plan\"", path, err)
	}
	var digest planDigest
	if unmarshalErr := json.Unmarshal(data, &digest); unmarshalErr != nil {
		return exitcode.Usagef("plan digest sidecar %s is not valid JSON: %v; re-run \"tofuops run plan\"", path, unmarshalErr)
	}
	if digest.Env != env {
		return exitcode.Usagef("plan digest sidecar %s records env %q, not %q; re-run \"tofuops run plan\"", path, digest.Env, env)
	}
	if digest.PlanSHA256 != hash {
		return exitcode.Usagef("plan %s does not match the digest sidecar %s for env %s; re-run \"tofuops run plan\"", planPath, path, env)
	}
	return nil
}
