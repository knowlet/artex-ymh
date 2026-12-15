# Multi-review governance (advisory-only foundation)

This package adds a deterministic risk-escalation summary for independently obtained, read-only assessments. It does not dispatch agents, change existing approval settings, execute tools, or authorize actions.

## Trust boundary

The caller must provide the expected reviewer identities from trusted configuration and bind each observation to a current, immutable action-and-policy scope from authenticated records. Do not take either identity or scope from model-generated text. The common scope is not the existing profile-specific advisory fingerprint. Identity uniqueness alone does not establish reviewer independence. Review and expiration timestamps must also come from trusted records, with expiration bounded by the effective policy; the caller supplies trusted current time.

The summary requires additional human scrutiny when any expected reviewer is absent, risks disagree, any risk is high, critical or unknown, or any assessment recommends denial or further investigation, regardless of the reported risk. The summary distinguishes elevated risk, disagreement and adverse advice. An invalid reviewer set, unexpected or repeated identity, mismatched scope, expired or invalid timestamps, invalid risk or recommendation returns an error and an escalation-required result. Expiration is exclusive: an observation expiring at the supplied current time is no longer valid. No combination of reviews grants authorization. The existing human decision and audit boundary remains separate.

## Current scope

The implementation is a pure Go helper in approvalreview, with no new dependencies, I/O, API, database migration or runtime configuration. It is not yet wired into the existing advisory handler, and does not establish reviewer identities, trusted timestamp provenance, policy-bounded lifetime, scope freshness, storage durability or runtime enforcement on its own. The maximum of eight reviewers is a conservative initial bound, not a benchmark-derived setting.

Reference: https://github.com/markmini1234/ARTEX-Ultra/blob/main/docs/security-evolution/08-rbac-and-approval.md (separation of duties and independent approvals; this helper does not implement Ultra's human RBAC or dual-approval system).

## Tests

Run `go test -race ./approvalreview`. The focused tests use synthetic metadata and require no models, network, target systems or PostgreSQL.
