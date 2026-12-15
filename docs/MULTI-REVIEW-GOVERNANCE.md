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

## Offline integrity verification

The independently implemented integrity helpers in `approvalreview/integrity.go` draw on Ultra's audit hash chains and Ed25519 release signatures. They deliberately do not load policy, execute actions or create signing keys.

- Audit records use SHA-256 over the ASCII domain prefix `artex-review-audit-record-v1` plus NUL, followed by the 32-byte stream digest, 8-byte big-endian sequence, 32-byte predecessor digest and 32-byte payload digest. The first predecessor is all zeroes.
- The signed checkpoint uses the ASCII prefix `artex-review-audit-checkpoint-v1` plus NUL, followed by the stream digest, 8-byte big-endian record count and 32-byte head digest. Verification rejects missing, reordered, duplicated, modified or incorrectly linked records against the independently trusted checkpoint.
- The policy manifest signs the ASCII prefix `artex-review-policy-manifest-v1` plus NUL, followed by the 32-byte security-domain digest, 8-byte big-endian revision and SHA-256 of the exact document bytes. Verification requires a pinned Ed25519 public key, expected domain and trusted minimum revision.
- This is a new format, not binary-compatible with ARTEX-Ultra. The trusted checkpoint and minimum revision must live outside the untrusted export, with appropriate rollback protection. The caller must verify exported redacted payload bytes against their digests. The helpers do not create persistent audit storage, rotate keys, or verify policy semantics. No runtime enforcement is implied.

Design references: [Ultra audit hashing](https://github.com/markmini1234/ARTEX-Ultra/blob/main/security/audit/hash.go), [Ultra release signing](https://github.com/markmini1234/ARTEX-Ultra/blob/main/security/release/sign.go). Both repositories declare AGPL-3.0 licenses; the integrity helper is a separate implementation, not copied upstream source.
