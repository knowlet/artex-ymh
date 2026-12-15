package approvalreview

import (
	"crypto/ed25519"
	"crypto/sha256"
	"testing"
)

func TestVerifyAuditPrefix(t *testing.T) {
	pub, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	stream := sha256.Sum256([]byte("fixture-stream"))
	first := AuditRecord{Sequence: 1, Payload: sha256.Sum256([]byte("redacted one"))}
	second := AuditRecord{Sequence: 2, Previous: AuditRecordDigest(stream, first), Payload: sha256.Sum256([]byte("redacted two"))}
	checkpoint := AuditCheckpoint{Stream: stream, Count: 2, Head: AuditRecordDigest(stream, second)}
	signature := ed25519.Sign(private, checkpoint.signingBytes())
	changed := second
	changed.Payload = sha256.Sum256([]byte("changed"))
	badLink := second
	badLink.Previous = IntegrityDigest{}
	for _, tc := range []struct {
		name    string
		records []AuditRecord
		valid   bool
	}{
		{"valid", []AuditRecord{first, second}, true},
		{"truncated", []AuditRecord{first}, false},
		{"reordered", []AuditRecord{second, first}, false},
		{"tampered", []AuditRecord{first, changed}, false},
		{"broken link", []AuditRecord{first, badLink}, false},
		{"duplicated", []AuditRecord{first, first}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := VerifyAuditPrefix(pub, signature, checkpoint, tc.records); (err == nil) != tc.valid {
				t.Fatalf("valid=%v err=%v", tc.valid, err)
			}
		})
	}
	wrong := checkpoint
	wrong.Stream = sha256.Sum256([]byte("another stream"))
	if VerifyAuditPrefix(pub, signature, wrong, []AuditRecord{first, second}) == nil {
		t.Fatal("accepted another stream")
	}
	if VerifyAuditPrefix(nil, signature, checkpoint, []AuditRecord{first, second}) == nil {
		t.Fatal("accepted missing trusted key")
	}
}

func TestVerifyPolicyManifest(t *testing.T) {
	pub, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	domain := sha256.Sum256([]byte("fixture-domain"))
	policy := []byte("synthetic policy")
	manifest := PolicyManifest{Domain: domain, Revision: 2, Content: sha256.Sum256(policy)}
	signature := ed25519.Sign(private, manifest.signingBytes())
	if err := VerifyPolicyManifest(pub, signature, domain, 2, manifest, policy); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		key      ed25519.PublicKey
		sig      []byte
		domain   IntegrityDigest
		revision uint64
		policy   []byte
	}{
		{"rollback", pub, signature, domain, 3, policy},
		{"modified bytes", pub, signature, domain, 2, []byte("changed")},
		{"wrong domain", pub, signature, sha256.Sum256([]byte("another domain")), 2, policy},
		{"missing key", nil, signature, domain, 2, policy},
		{"bad signature", pub, make([]byte, ed25519.SignatureSize), domain, 2, policy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if VerifyPolicyManifest(tc.key, tc.sig, tc.domain, tc.revision, manifest, tc.policy) == nil {
				t.Fatal("accepted invalid manifest")
			}
		})
	}
}
