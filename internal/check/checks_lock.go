package check

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/state"
)

// checkLockConflict refuses dynamodb locks when the repo also uses a lockfile.
func checkLockConflict(_ context.Context, env *Env, check Check) *Finding {
	cfg := env.Cfg
	if cfg.Lock.Mode != "dynamodb" || env.Repo == nil {
		return nil
	}
	if !env.Repo.Backend.UseLockfile {
		return nil
	}
	source := env.Repo.Backend.SourceFile
	if source == "" {
		source = "state.tf"
	}
	resource := filepath.ToSlash(filepath.Join(cfg.Repo.TFDir, source))
	return failureFix(check, resource, "lock.mode=dynamodb and use_lockfile=true",
		"use_lockfile=false with dynamodb locks or lock.mode=s3",
		"set `use_lockfile = false` in "+resource+" or set `lock.mode: s3` in `tofuops.yaml`")
}

// checkDynamoTable verifies the optional DynamoDB lock table.
func checkDynamoTable(ctx context.Context, env *Env, check Check) *Finding {
	cfg := env.Cfg
	if cfg.Lock.Mode != "dynamodb" {
		return nil
	}
	name := cfg.Lock.DynamoDBTable
	resource := fmt.Sprintf("arn:aws:dynamodb:%s:%s:table/%s", cfg.Region, cfg.AccountID, name)
	expected := "status=ACTIVE pitr=true deletion_protection=true"
	table, err := env.Ports.Dynamo().DescribeTable(ctx, name)
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return failure(check, resource, "table "+name+" missing", expected)
		}
		return portFailure(check, resource, err)
	}
	pitr, err := env.Ports.Dynamo().DescribePITR(ctx, name)
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return failure(check, resource, "table "+name+" missing", expected)
		}
		return portFailure(check, resource, err)
	}
	if table.Status != "ACTIVE" || !pitr || !table.DeletionProtection {
		observed := fmt.Sprintf("status=%s pitr=%t deletion_protection=%t", table.Status, pitr, table.DeletionProtection)
		return failure(check, resource, observed, expected)
	}
	return nil
}

// checkStaleLock reports a state lock older than 30 minutes.
func checkStaleLock(ctx context.Context, env *Env, check Check) *Finding {
	cfg := env.Cfg
	lockKey := cfg.LockObjectKey(env.Env)
	resource := "s3://" + cfg.Bucket() + "/" + lockKey
	status, err := state.Status(ctx, env.Ports.Bucket(), cfg.Bucket(), cfg.StateKey(env.Env))
	if err != nil {
		return portFailure(check, resource, err)
	}
	if !status.Present || !status.Stale {
		return nil
	}
	holder := status.Holder
	if holder == "" {
		holder = "unknown"
	}
	observed := fmt.Sprintf("%s present held by %s for %s", lockKey, holder, status.Age.Round(time.Second))
	return failureFix(check, resource, observed, "no lock older than "+state.LockStaleAfter.String(),
		"run `tofuops lock release --env "+env.Env+" --confirm="+env.Env+"`")
}
