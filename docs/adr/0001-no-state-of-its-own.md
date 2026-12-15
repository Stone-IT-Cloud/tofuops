# ADR 0001: No state of its own

## Status

Accepted.

## Context

Every operation needs a source of truth that cannot drift from the real infrastructure. A local database or hidden manifest would become a second state to protect, back up and reconcile with AWS.

## Decision

tofuops keeps no state of its own. Every run reads live AWS plus `tofuops.yaml`, compares them, closes the gap and exits with a code that reports what happened. Derived names are computed by `internal/config` and never stored elsewhere.

## Consequences

Runs are idempotent and safe to repeat, and a lost laptop deletes nothing. Every command needs the AWS read permissions of the resources it inspects, and a run with stale credentials fails loudly instead of writing against a remembered snapshot.
