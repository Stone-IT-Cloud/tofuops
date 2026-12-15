# Security

This guide explains how `tofuops` keeps your state backend safe: what the approval contract forbids, why `setup` never deletes anything, how a bucket in the wrong region is refused and how a bucket policy that other teams also write is merged.

## The approval contract

`tofuops setup` converges, it does not destroy. It reads live AWS, computes the desired configuration from `tofuops.yaml` and issues only the calls needed to close the gap, so it contains no delete call at all — no bucket delete, no object delete, no policy-statement delete, no KMS key schedule-deletion. The guarantee is enforced twice in every build: the semgrep rule `tofuops-no-delete-outside-approval` fails when a `Delete*` call appears in the setup package, and the AST scan in `internal/backend/setup_ports_test.go` fails when `setup.go`, `policy.go`, `desired.go` or `reconciler.go` references a selector whose name starts with `Delete` or `ScheduleKeyDeletion`.

The single exception is the setup lock. `internal/backend/lock.go` writes the object `tofuops/setup.lock` in the state bucket before reconciling and deletes that object — the exact version it wrote — when the run ends. That `DeleteObject` is the only delete call in the package, it targets the version this run wrote, and it is the one selector the AST scan whitelists. A lock write that returned no version refuses to release instead of deleting by key, because that would leave a delete marker that hides a successor's lock.

Every destructive operation on the roadmap (teardown, state rebuild) lives behind `internal/state/approval.go` instead. It requires a typed confirmation of the resource name, plus `TOFUOPS_ALLOW_DESTROY=1` for non-interactive runs, and it takes a backup first: if the backup fails, the operation never starts.

## Nothing foreign is overwritten

- **Bucket policy**: statements whose `Sid` does not start with `Tofuops` are kept in their original order, and statements whose `Sid` starts with `Tofuops` belong to tofuops and are replaced by the managed set. A policy tofuops cannot parse is never overwritten: the run stops with exit 2 naming the bucket and issues no `PutBucketPolicy` call.
- **Bucket tags**: tofuops writes `managed-by=tofuops`, `project=<project>` and `component=opentofu-state`; every other tag on the bucket is preserved.
- **Version history**: `setup` only ever sets versioning to `Enabled`. It never suspends versioning, because that would stop the version history of your state.

## Region mismatch

An S3 bucket cannot be moved between regions. When the state bucket already exists and `GetBucketLocation` reports a region other than `region` in `tofuops.yaml`, `setup` aborts with exit 2 naming the bucket and both regions, before it writes anything — not even the lock object, because the lock lives inside the state bucket and is taken only after the location check. The fix is a configuration whose `region` matches where the bucket lives, or a new `state.bucket`; the default bucket name already carries the account id, so two accounts never collide.

A bucket name that is already taken globally — another account owns it — makes the create call fail with `BucketAlreadyExists`. `setup` reports it as a configuration error (exit 2) naming the bucket and `state.bucket` and does not retry.

## Policy merge rule

`tofuops` manages exactly one bucket policy statement in this release:

```json
{"Sid":"TofuopsDenyInsecureTransport","Effect":"Deny","Principal":"*","Action":"s3:*","Resource":["arn:aws:s3:::<bucket>","arn:aws:s3:::<bucket>/*"],"Condition":{"Bool":{"aws:SecureTransport":"false"}}}
```

`MergeBucketPolicy(existing, desired)` keeps every statement whose `Sid` does not start with `Tofuops` in its original order, drops the existing statements whose `Sid` starts with `Tofuops` and appends the managed statements. The merged document is written only when its canonical JSON differs from the policy the bucket already holds, so a second run issues no write. Use a `Sid` that does not start with `Tofuops` for every statement you add yourself: a statement with that prefix is treated as tofuops-owned and replaced.

## Concurrency lock

Two `setup` runs against the same bucket must not interleave. Before reconciling the remaining steps — and after the bucket exists in the configured region with versioning enabled, so the lock always carries a version — `setup` writes `tofuops/setup.lock` with `IfNoneMatch: "*"` and the document `{"holder":"<caller arn>","since":"<RFC3339>","ttl_seconds":900}`. When the object already exists, `setup` reads it and refuses with exit 2 naming the holder, its `since` timestamp and the age of the lock while the lock is younger than 15 minutes. A lock older than 15 minutes is stale: `setup` replaces it with `IfMatch` on the ETag it read, so a writer that lost the race fails the precondition instead of replacing a lock another run just took, and retries the age check once when the object changed in between. A takeover never deletes the lock: the only delete is the release of the version the run itself wrote. `--dry-run` takes no lock and writes nothing at all.

## Audit record

Every run that gets past the account check appends one record to the audit log with `command: "setup"`, the bucket, the account, the region, the caller ARN, the result (`ok`, `drift` or `error`), the exit code and the duration in milliseconds. The record carries no per-resource detail and no secret value: the schema of the audit log has no field a secret payload could land in.
