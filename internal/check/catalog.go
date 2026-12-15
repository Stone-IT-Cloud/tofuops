// Package check implements the read-only catalogue of checks of tofuops: the
// stable check identifiers, the desired-state comparisons over the AWS ports,
// the OpenTofu repository and the secret payloads, the runner that sorts and
// summarises findings, and the text and Markdown renderers of the catalogue.
package check

import (
	"context"
	"fmt"
	"strings"
)

// Severity values of a Finding.
const (
	SeverityFail = "FAIL"
	SeverityWarn = "WARN"
	SeverityInfo = "INFO"
)

// Scope values of a Check.
const (
	ScopeAlways  = "always"
	ScopeEnv     = "env"
	ScopeRepo    = "repo"
	ScopeSecrets = "secrets"
)

// Finding is the result of one failing check. Observed, Expected and
// Remediation are always filled when a check fails.
type Finding struct {
	ID          string `json:"id"`
	Severity    string `json:"severity"`
	Resource    string `json:"resource"`
	Observed    string `json:"observed"`
	Expected    string `json:"expected"`
	Remediation string `json:"remediation"`
}

// Check is one entry of the catalogue. IDs are a stable API.
type Check struct {
	ID          string
	Severity    string
	Title       string
	Condition   string
	Remediation string
	Scope       string
	Run         func(ctx context.Context, env *Env) *Finding
}

// checkFunc is the run function of a catalogue entry with access to its own
// metadata, so every finding reuses the table's ID, severity and remediation.
type checkFunc func(ctx context.Context, env *Env, check Check) *Finding

// newCheck builds one catalogue entry and closes its run function over its
// metadata.
func newCheck(id, severity, title, condition, remediation, scope string, run checkFunc) Check {
	entry := Check{
		ID:          id,
		Severity:    severity,
		Title:       title,
		Condition:   condition,
		Remediation: remediation,
		Scope:       scope,
	}
	entry.Run = func(ctx context.Context, env *Env) *Finding {
		return run(ctx, env, entry)
	}
	return entry
}

// catalog is the ordered catalogue of issue #11. IDs are a stable API.
var catalog = []Check{
	newCheck("AWS-001", SeverityFail, "AWS account matches",
		"`sts:GetCallerIdentity` account ≠ `cfg.account_id`",
		"use credentials for the configured account and re-run `tofuops check`", ScopeAlways, checkAWSAccount),
	newCheck("AWS-002", SeverityWarn, "caller is not the account root",
		"caller ARN is the account root (`:root`)",
		"assume an IAM role or use an IAM user instead of root credentials", ScopeAlways, checkAWSRoot),

	newCheck("BK-001", SeverityFail, "state bucket exists in the configured region",
		"`HeadBucket` missing or `GetBucketLocation` ≠ `cfg.region`",
		"run `tofuops setup` or fix `region` and `state.bucket` in `tofuops.yaml`", ScopeAlways, checkBucketExists),
	newCheck("BK-002", SeverityFail, "bucket versioning is enabled",
		"versioning not `Enabled`",
		"run `tofuops setup`", ScopeAlways, checkBucketVersioning),
	newCheck("BK-003", SeverityFail, "bucket encryption matches state.sse",
		"no encryption present, algorithm mismatch with `state.sse`, or bucket key disabled",
		"run `tofuops setup`", ScopeAlways, checkBucketEncryption),
	newCheck("BK-004", SeverityFail, "public access is blocked",
		"any of the four public access block flags false or block absent",
		"run `tofuops setup`", ScopeAlways, checkBucketPublicAccess),
	newCheck("BK-005", SeverityFail, "bucket ownership disables ACLs",
		"ownership controls ≠ `BucketOwnerEnforced`",
		"run `tofuops setup`", ScopeAlways, checkBucketOwnership),
	newCheck("BK-006", SeverityFail, "bucket policy denies insecure transport",
		"bucket policy (after merge check) lacks the `TofuopsDenyInsecureTransport` statement with the current bucket ARNs",
		"run `tofuops setup`", ScopeAlways, checkBucketPolicy),
	newCheck("BK-007", SeverityFail, "lifecycle keeps versions and aborts uploads",
		"lifecycle missing the noncurrent-expiration rule (≥90d) or the abort-MPU rule (≤7d)",
		"run `tofuops setup`", ScopeAlways, checkBucketLifecycle),
	newCheck("BK-008", SeverityWarn, "bucket is tagged as managed by tofuops",
		"bucket tags missing `managed-by=tofuops`",
		"run `tofuops setup`", ScopeAlways, checkBucketTags),

	newCheck("LK-001", SeverityFail, "lock mode matches the repository lockfile",
		"`lock.mode == dynamodb` while repo `Backend.UseLockfile` is true",
		"set `use_lockfile = false` in the backend block or set `lock.mode: s3` in `tofuops.yaml`", ScopeAlways, checkLockConflict),
	newCheck("LK-002", SeverityFail, "DynamoDB lock table is healthy",
		"configured DynamoDB table missing, not ACTIVE, PITR off, or deletion protection off",
		"run `tofuops setup`", ScopeAlways, checkDynamoTable),
	newCheck("LK-003", SeverityFail, "no stale state lock is held",
		"`<state key>.tflock` present and older than 30 minutes (name it in the finding)",
		"run `tofuops lock release --env <env> --confirm=<env>`", ScopeEnv, checkStaleLock),

	newCheck("ST-001", SeverityFail, "state object exists",
		"state object missing for a configured env",
		"apply the configuration or restore a backed-up state before running tofu", ScopeEnv, checkStateExists),
	newCheck("ST-002", SeverityFail, "state object is not empty",
		"state object empty (size 0)",
		"restore a non-empty state version with `tofuops state restore` or re-apply the stack", ScopeEnv, checkStateNotEmpty),
	newCheck("ST-003", SeverityWarn, "state object is encrypted",
		"first byte of the state object is `{` (not encrypted client-side)",
		"enable the OpenTofu `encryption` block and migrate the state encryption", ScopeEnv, checkStateEncrypted),
	newCheck("ST-004", SeverityWarn, "state object has a recovery point",
		"fewer than 2 versions on the state object (no recovery point)",
		"run `tofuops setup` and apply again so versioning keeps a second version", ScopeEnv, checkStateVersions),

	newCheck("KM-001", SeverityFail, "KMS key exists and is enabled",
		"env KMS key missing, disabled or pending deletion",
		"run `tofuops setup`", ScopeEnv, checkKMSKeyEnabled),
	newCheck("KM-002", SeverityFail, "KMS key rotation is enabled",
		"env KMS key rotation disabled",
		"run `tofuops setup`", ScopeEnv, checkKMSRotation),
	newCheck("KM-003", SeverityFail, "KMS alias points at the env key",
		"alias `<project>-tfstate-<env>` missing or pointing at another key",
		"run `tofuops setup`", ScopeEnv, checkKMSAlias),
	newCheck("KM-004", SeverityWarn, "KMS key policy grants the deploy role",
		"key policy does not reference the deploy role ARN",
		"run `tofuops setup`", ScopeEnv, checkKMSPolicy),

	newCheck("ID-001", SeverityFail, "GitHub OIDC provider is usable",
		"GitHub OIDC provider missing (per config/discovery) or client id list lacks `sts.amazonaws.com`",
		"run `tofuops setup` or set `github.oidc_provider_arn` in `tofuops.yaml`", ScopeAlways, checkOIDC),
	newCheck("ID-002", SeverityFail, "plan role matches the desired document",
		"plan role missing, trust policy differs (normalised) from `backend.PlanTrust`, or inline policy differs from `backend.PlanRolePolicy`",
		"run `tofuops setup`", ScopeAlways, checkPlanRole),
	newCheck("ID-003", SeverityFail, "deploy role matches the desired document",
		"any `deploy-<env>` role missing, trust `sub` not exactly `repo:<org>/<repo>:environment:<env>`, or inline policy differs",
		"run `tofuops setup`", ScopeEnv, checkDeployRole),
	newCheck("ID-004", SeverityFail, "deploy role carries the permissions boundary",
		"configured permissions boundary not attached to a deploy role",
		"run `tofuops setup`", ScopeEnv, checkPermissionsBoundary),
	newCheck("ID-005", SeverityFail, "managed role inline policies match",
		"plan or deploy role inline policy differs from the desired document (normalised JSON)",
		"run `tofuops setup`", ScopeAlways, checkInlinePolicies),
	newCheck("ID-006", SeverityWarn, "managed roles carry only managed policies",
		"managed roles carry inline or attached policies that `tofuops` does not manage",
		"remove or detach the foreign policy manually; `tofuops` never detaches it", ScopeAlways, checkForeignPolicies),

	newCheck("IAM-001", SeverityFail, "caller holds the bootstrap permissions",
		"`iam:SimulatePrincipalPolicy` reports one or more missing actions required by `tofuops setup` (or the caller cannot simulate, which warns)",
		bootstrapRemediation, ScopeAlways, checkBootstrapPermissions),

	newCheck("SEC-001", SeverityFail, "secret source is reachable",
		"secret source unreachable (per `secrets.kind`; `none` skips)",
		"fix the credentials or store configuration and run `tofuops setup`", ScopeSecrets, checkSecretReachable),
	newCheck("SEC-002", SeverityFail, "every sensitive variable has a secret key",
		"a `sensitive = true` variable in `variables.tf` has no key in the stored payload (or GitHub environment list)",
		"run `tofuops secrets add --env <env> --replace --from-file payload.json`", ScopeSecrets, checkSecretSensitiveKeys),
	newCheck("SEC-004", SeverityFail, "stored payload is readable",
		"stored payload (`ssm`/`sm`) is not a JSON object, or `github` lacks the token needed to list names",
		"fix the stored payload with `tofuops secrets add --env <env> --replace --from-file payload.json` or provide a GitHub token", ScopeSecrets, checkSecretPayload),
	newCheck("SEC-005", SeverityWarn, "GitHub secrets are declared sensitive",
		"`github` environment lists secret names that are not declared sensitive (stale)",
		"delete the stale GitHub environment secrets or declare the variables sensitive", ScopeSecrets, checkGitHubStaleSecrets),

	newCheck("REPO-001", SeverityFail, "backend block matches tofuops.yaml",
		"`tf/state.tf` backend differs from config: `bucket`, `workspace_key_prefix` vs `state.prefix`, `use_lockfile` vs `lock.mode`, `encrypt` true, or backend is `remote`/`cloud`",
		"edit the backend block of the repository to match `tofuops.yaml`", ScopeRepo, checkRepoBackend),
	newCheck("REPO-002", SeverityFail, "required_version is satisfied by tofu",
		"`required_version` not satisfiable by the running `tofu` version (e.g. `>= 1.15.8` against 1.13.x)",
		"set `required_version` in `tf/providers.tf` to a range the running tofu satisfies", ScopeRepo, checkRepoRequiredVersion),
	newCheck("REPO-003", SeverityWarn, "lockfile carries OpenTofu provider hashes",
		"`<tf_dir>/.terraform.lock.hcl` lacks `registry.opentofu.org` provider hashes",
		"run `tofu providers lock` for the supported platforms", ScopeRepo, checkRepoLockfile),
	newCheck("REPO-004", SeverityWarn, "gitignore covers state and plans",
		"repo `.gitignore` does not cover `*.tfstate`, `*.tfplan`, `*.auto.tfvars` literally or scoped to `tf_dir`",
		"add `*.tfstate`, `*.tfplan` and `*.auto.tfvars` to `.gitignore`, literally or prefixed with `<tf_dir>/`", ScopeRepo, checkRepoGitignore),
	newCheck("REPO-005", SeverityFail, "env tfvars exists and matches the env",
		"`envs/<env>.tfvars` missing, or `stack`/`env` attribute present and ≠ `<env>`",
		"run `tofuops env scaffold --env <env>` or fix the `stack` value", ScopeRepo, checkRepoTfvars),
	newCheck("REPO-006", SeverityFail, "tofu binary satisfies min_tofu_version",
		"`tofu` binary missing or older than `repo.min_tofu_version`",
		"install OpenTofu matching `repo.min_tofu_version` and re-run `tofuops check`", ScopeRepo, checkRepoTofuVersion),
	newCheck("REPO-007", SeverityWarn, "no stale plan files remain",
		"plan file older than 24h under `.tofuops/plans/`",
		"delete the stale plan files or re-run `tofuops run plan`", ScopeRepo, checkRepoStalePlans),
	newCheck("REPO-008", SeverityWarn, "pre-commit configuration matches the template",
		"`.pre-commit-config.yaml` missing or differs from the embedded template",
		"tofuops precommit install --repo .", ScopeRepo, checkRepoPreCommit),
	newCheck("REPO-009", SeverityWarn, "repository configures state encryption",
		"parsed repo has no `encryption { state … plan … }` block",
		"add an `encryption { state { … } plan { … } }` block to the repository", ScopeRepo, checkRepoEncryption),

	newCheck("AUD-001", SeverityFail, "audit log path is writable",
		"audit log path not writable (`audit.Probe`)",
		"set `TOFUOPS_AUDIT_LOG` to a writable path or fix the audit log permissions", ScopeAlways, checkAuditWritable),
}

// Catalog returns a copy of the ordered check catalogue.
func Catalog() []Check {
	return append([]Check(nil), catalog...)
}

// RenderMarkdown renders the catalogue as the Markdown document shared with
// docs/user/checks.md. It is the single owner of that document.
func RenderMarkdown() string {
	var out strings.Builder
	out.WriteString("# Check catalogue\n\n")
	out.WriteString("This table lists every check `tofuops check` runs, its severity, the condition that fails it and the remediation to apply, so you can go from a finding ID to the next command.\n\n")
	out.WriteString("The `SEC-*` checks (`SEC-001`, `SEC-002`, `SEC-004`, `SEC-005`) run only with `tofuops check --secrets`; without it they are skipped.\n\n")
	out.WriteString("| ID | Severity | Condition | Remediation |\n")
	out.WriteString("|----|----------|-----------|-------------|\n")
	for _, check := range catalog {
		fmt.Fprintf(&out, "| %s | %s | %s | %s |\n",
			markdownCell(check.ID), markdownCell(check.Severity),
			markdownCell(check.Condition), markdownCell(check.Remediation))
	}
	return out.String()
}

// RenderText renders the catalogue as aligned plain text.
func RenderText() string {
	idWidth, severityWidth, conditionWidth := len("ID"), len("SEVERITY"), len("CONDITION")
	for _, check := range catalog {
		idWidth = max(idWidth, len(check.ID))
		severityWidth = max(severityWidth, len(check.Severity))
		conditionWidth = max(conditionWidth, len(check.Condition))
	}
	var out strings.Builder
	fmt.Fprintf(&out, "%-*s  %-*s  %-*s  %s\n", idWidth, "ID", severityWidth, "SEVERITY", conditionWidth, "CONDITION", "REMEDIATION")
	for _, check := range catalog {
		fmt.Fprintf(&out, "%-*s  %-*s  %-*s  %s\n", idWidth, check.ID, severityWidth, check.Severity,
			conditionWidth, check.Condition, check.Remediation)
	}
	return out.String()
}

// markdownCell escapes the pipe separator inside one table cell.
func markdownCell(value string) string {
	return strings.ReplaceAll(strings.TrimSpace(value), "|", "\\|")
}
