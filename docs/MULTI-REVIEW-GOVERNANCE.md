# Multi-review governance (advisory-only foundation)

This package adds a deterministic risk-escalation summary for independently obtained, read-only assessments. It does not dispatch agents, change existing approval settings, execute tools, or authorize actions.

## Trust boundary

The caller must provide the expected reviewer identities from trusted configuration and bind each observation to a current, immutable action-and-policy scope from authenticated records. Do not take either identity or scope from model-generated text. The common scope is not the existing profile-specific advisory fingerprint. Identity uniqueness alone does not establish reviewer independence.

The summary requires additional human scrutiny when any expected reviewer is absent, risks disagree, or any risk is high, critical or unknown. An invalid reviewer set, unexpected or repeated identity, mismatched scope, or invalid risk returns an error and an escalation-required result. No combination of reviews grants authorization. The existing human decision and audit boundary remains separate.

## Current scope

The implementation is a pure Go helper in approvalreview, with no new dependencies, I/O, API, database migration or runtime configuration. It is not yet wired into the existing advisory handler, and does not establish reviewer identities, scope freshness, storage durability or runtime enforcement on its own. The maximum of eight reviewers is a conservative initial bound, not a benchmark-derived setting.

Reference: https://github.com/markmini1234/ARTEX-Ultra/blob/main/docs/security-evolution/08-rbac-and-approval.md (separation of duties and independent approvals; this helper does not implement Ultra's human RBAC or dual-approval system).

## Tests

Run `go test -race ./approvalreview`. The focused tests use synthetic metadata and require no models, network, target systems or PostgreSQL.
