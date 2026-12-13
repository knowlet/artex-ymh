package server

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestAccessTokenIssuanceContract(t *testing.T) {
	key := []byte("local-test-key-not-for-production-000000")
	now := time.Now()
	valid, err := signJWT(key, 1)
	if err != nil {
		t.Fatal(err)
	}
	claims, err := parseAccessToken(valid, key)
	if err != nil || claims.Ver != 1 {
		t.Fatalf("issued token failed validation: %v", err)
	}

	for _, tc := range []struct {
		name    string
		method  jwt.SigningMethod
		subject string
		exp     *jwt.NumericDate
	}{
		{"different algorithm", jwt.SigningMethodHS384, "ARTEX", jwt.NewNumericDate(now.Add(time.Hour))},
		{"missing expiration", jwt.SigningMethodHS256, "ARTEX", nil},
		{"expired", jwt.SigningMethodHS256, "ARTEX", jwt.NewNumericDate(now.Add(-time.Hour))},
		{"missing subject", jwt.SigningMethodHS256, "", jwt.NewNumericDate(now.Add(time.Hour))},
		{"different subject", jwt.SigningMethodHS256, "other", jwt.NewNumericDate(now.Add(time.Hour))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token, err := jwt.NewWithClaims(tc.method, authClaims{
				Ver: 1,
				RegisteredClaims: jwt.RegisteredClaims{
					Subject:   tc.subject,
					ExpiresAt: tc.exp,
					IssuedAt:  jwt.NewNumericDate(now),
				},
			}).SignedString(key)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := parseAccessToken(token, key); err == nil {
				t.Fatal("token outside issuance contract was accepted")
			}
		})
	}
}
