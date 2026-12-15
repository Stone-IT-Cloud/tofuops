# ADR 0008: Three stores, one payload

## Status

Accepted.

## Context

Teams store environment secrets in SSM Parameter Store, AWS Secrets Manager or GitHub environment secrets. A different payload shape per store would force operators to rewrite their files when they switch.

## Decision

One JSON object per environment is the payload contract for all three stores: `ssm` stores it at `/<prefix>/<env>`, `sm` at `<prefix>/<env>` and `github` as one environment secret per key. The store adapters implement one interface and share the payload validation of `internal/vault`; the `github` adapter seals every value with NaCl `box.SealAnonymous` and supports listing names only.

## Consequences

Operators switch stores by editing `secrets.kind` and the prefix, keeping the same payload file. The `github` store cannot read values back, which is documented as a property of the store rather than hidden.
