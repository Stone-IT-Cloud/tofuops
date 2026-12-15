package check

import (
	"context"
	"strings"
)

const stsResource = "sts:CallerIdentity"

// checkAWSAccount verifies that STS reports the configured AWS account.
func checkAWSAccount(ctx context.Context, env *Env, check Check) *Finding {
	identity, err := env.Ports.STS().CallerIdentity(ctx)
	if err != nil {
		return portFailure(check, stsResource, err)
	}
	if identity.Account != env.Cfg.AccountID {
		return failure(check, stsResource, "account="+identity.Account, "account="+env.Cfg.AccountID)
	}
	return nil
}

// checkAWSRoot warns when the caller is the account root user.
func checkAWSRoot(ctx context.Context, env *Env, check Check) *Finding {
	identity, err := env.Ports.STS().CallerIdentity(ctx)
	if err != nil {
		return portFailure(check, stsResource, err)
	}
	if strings.HasSuffix(identity.ARN, ":root") {
		return failure(check, stsResource, "caller ARN "+identity.ARN, "a role or IAM user ARN, not the account root")
	}
	return nil
}
