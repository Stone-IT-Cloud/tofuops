# ADR 0003: DynamoDB lock is optional and off by default

## Status

Accepted.

## Context

OpenTofu supports native S3 locking with `use_lockfile`, and many repositories no longer need a DynamoDB table. Forcing a table would create an extra AWS resource and extra permissions for every project.

## Decision

`lock.mode` defaults to `s3`, and `none` disables locking. `dynamodb` is opt-in and requires `lock.dynamodb_table`; when selected, `setup` creates the table with point-in-time recovery and deletion protection. Check `LK-001` refuses a configuration whose `lock.mode` disagrees with the repository backend `use_lockfile`, and `lock.mode: s3` issues no DynamoDB call.

## Consequences

Default configurations need no DynamoDB table, while repositories that still use it keep a fully managed table. The conflict rule catches the mismatch before any write.
