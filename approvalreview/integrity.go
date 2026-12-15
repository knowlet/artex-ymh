package approvalreview

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"errors"
)

// IntegrityDigest is a SHA-256 digest of an immutable, already-redacted record.
type IntegrityDigest [sha256.Size]byte

// AuditRecord links the digest of a redacted advisory record to its predecessor.
// Sequence numbers begin at one. The first record links to a zero digest.
type AuditRecord struct {
	Sequence uint64
	Previous IntegrityDigest
	Payload  IntegrityDigest
}

// AuditCheckpoint identifies the complete prefix of one audit stream. Its
// signature must be verified with a public key trusted outside the audit store.
type AuditCheckpoint struct {
	Stream   IntegrityDigest
	Count    uint64
	Head     IntegrityDigest
}

// AuditRecordDigest uses a domain-separated, fixed-width encoding.
func AuditRecordDigest(stream IntegrityDigest, record AuditRecord) IntegrityDigest {
	h := sha256.New()
	h.Write([]byte("artex-review-audit-record-v1\x00"))
	h.Write(stream[:])
	var seq [8]byte
	binary.BigEndian.PutUint64(seq[:], record.Sequence)
	h.Write(seq[:])
	h.Write(record.Previous[:])
	h.Write(record.Payload[:])
	var digest IntegrityDigest
	copy(digest[:], h.Sum(nil))
	return digest
}

func (c AuditCheckpoint) signingBytes() []byte {
	out := []byte("artex-review-audit-checkpoint-v1\x00")
	out = append(out, c.Stream[:]...)
	var count [8]byte
	binary.BigEndian.PutUint64(count[:], c.Count)
	out = append(out, count[:]...)
	return append(out, c.Head[:]...)
}

// VerifyAuditPrefix validates an exported prefix against a signed checkpoint.
// The expected checkpoint must be selected independently from the export;
// accepting an older valid checkpoint cannot detect rollback. Callers must
// separately verify that each payload digest matches the actual redacted record.
func VerifyAuditPrefix(key ed25519.PublicKey, signature []byte, expected AuditCheckpoint, records []AuditRecord) error {
	if expected.Stream == (IntegrityDigest{}) || len(key) != ed25519.PublicKeySize ||
		len(signature) != ed25519.SignatureSize ||
		!ed25519.Verify(key, expected.signingBytes(), signature) {
		return errors.New("invalid audit checkpoint signature or stream")
	}
	if uint64(len(records)) != expected.Count {
		return errors.New("audit prefix length mismatch")
	}
	var head IntegrityDigest
	for i, record := range records {
		if record.Sequence != uint64(i)+1 || record.Previous != head {
			return errors.New("audit record sequence or predecessor mismatch")
		}
		head = AuditRecordDigest(expected.Stream, record)
	}
	if head != expected.Head {
		return errors.New("audit checkpoint head mismatch")
	}
	return nil
}

// PolicyManifest binds a policy document digest to its revision and security
// domain. It is an offline authenticity check, not a policy loader.
type PolicyManifest struct {
	Domain   IntegrityDigest
	Revision uint64
	Content  IntegrityDigest
}

func (m PolicyManifest) signingBytes() []byte {
	out := []byte("artex-review-policy-manifest-v1\x00")
	out = append(out, m.Domain[:]...)
	var revision [8]byte
	binary.BigEndian.PutUint64(revision[:], m.Revision)
	out = append(out, revision[:]...)
	return append(out, m.Content[:]...)
}

// VerifyPolicyManifest verifies the exact policy bytes against a pinned public
// key, expected domain and minimum revision supplied by trusted local state.
// It neither installs policies nor interprets policy contents.
func VerifyPolicyManifest(key ed25519.PublicKey, signature []byte, domain IntegrityDigest, minimumRevision uint64, manifest PolicyManifest, policy []byte) error {
	if domain == (IntegrityDigest{}) || manifest.Domain != domain ||
		manifest.Revision == 0 || manifest.Revision < minimumRevision ||
		manifest.Content != sha256.Sum256(policy) {
		return errors.New("policy manifest scope, revision or digest mismatch")
	}
	if len(key) != ed25519.PublicKeySize || len(signature) != ed25519.SignatureSize ||
		!ed25519.Verify(key, manifest.signingBytes(), signature) {
		return errors.New("invalid policy manifest signature")
	}
	return nil
}
