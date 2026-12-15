package check

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
)

// bootstrapRemediation points the operator at the documented profile; the
// finding appends the missing actions.
const bootstrapRemediation = "grant the missing actions listed under Bootstrap permissions in docs/user/security.md#bootstrap-permissions"

// IAM policy simulation constants of the IAM-001 check.
const (
	iamSimulationResource  = "iam:SimulatePrincipalPolicy"
	simulationNotPermitted = "simulation not permitted"
)

// checkBootstrapPermissions verifies the caller can issue every bootstrap
// action of setup for the configured environment. STS supplies the caller ARN
// and proves the credentials are live; IAM policy simulation evaluates the
// action set without performing any call.
func checkBootstrapPermissions(ctx context.Context, env *Env, check Check) *Finding {
	identity, err := env.Ports.STS().CallerIdentity(ctx)
	if err != nil {
		return portFailure(check, stsResource, err)
	}
	resource := "caller:" + identity.ARN
	actions := BootstrapActions(env.Cfg)
	expected := fmt.Sprintf("all %d bootstrap actions for env %s allowed", len(actions), bootstrapEnvName(env))
	results, err := env.Ports.IAM().SimulatePrincipalPolicy(ctx, identity.ARN, actions)
	if err != nil {
		if errors.Is(err, awsapi.ErrAccessDenied) {
			return simulationWarning(check, resource, expected)
		}
		return portFailure(check, resource, err)
	}
	missing := missingBootstrapActions(actions, results)
	if len(missing) == 0 {
		return nil
	}
	return failureFix(check, resource, strings.Join(missing, ", "), expected,
		fmt.Sprintf("%s; missing: %s", bootstrapRemediation, strings.Join(missing, ", ")))
}

// bootstrapEnvName resolves the environment the check reports: the --env in
// scope, or the first configured environment.
func bootstrapEnvName(env *Env) string {
	if env.Env != "" {
		return env.Env
	}
	return env.Cfg.Envs()[0]
}

// simulationWarning is the WARN finding when the caller lacks
// iam:SimulatePrincipalPolicy: never a FAIL, because the simulation itself was
// refused rather than any action proven missing.
func simulationWarning(check Check, resource, expected string) *Finding {
	return &Finding{
		ID:          check.ID,
		Severity:    SeverityWarn,
		Resource:    resource,
		Observed:    simulationNotPermitted,
		Expected:    expected,
		Remediation: "grant " + iamSimulationResource + " to the caller, or run the documented admin check in docs/user/security.md#bootstrap-permissions",
	}
}

// missingBootstrapActions returns the sorted actions of the action set that
// the simulation did not allow, treating an action absent from the results as
// missing too.
func missingBootstrapActions(actions []string, results []awsapi.SimulationResult) []string {
	allowed := make(map[string]bool, len(results))
	for _, result := range results {
		if result.Allowed {
			allowed[result.Action] = true
		}
	}
	missing := make([]string, 0)
	for _, action := range actions {
		if !allowed[action] {
			missing = append(missing, action)
		}
	}
	slices.Sort(missing)
	return missing
}
