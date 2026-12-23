package jwtauth

import (
	"crypto/rand"
	"crypto/rsa"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestNewVerifierRejectsInvalidPublicKey(t *testing.T) {
	key := &newTestRSAKey(t).PublicKey
	shortModulus := new(big.Int).Rsh(key.N, 1)
	shortModulus.SetBit(shortModulus, 0, 1)
	type testCase struct {
		name string
		key  *rsa.PublicKey
	}
	tests := []testCase{
		{name: "nil key"},
		{name: "nil modulus", key: &rsa.PublicKey{E: key.E}},
		{name: "short modulus", key: &rsa.PublicKey{N: shortModulus, E: key.E}},
		{name: "even modulus", key: &rsa.PublicKey{N: new(big.Int).SetBit(key.N, 0, 0), E: key.E}},
		{name: "negative modulus", key: &rsa.PublicKey{N: new(big.Int).Neg(key.N), E: key.E}},
		{name: "small exponent", key: &rsa.PublicKey{N: key.N, E: 1}},
		{name: "even exponent", key: &rsa.PublicKey{N: key.N, E: 4}},
	}

	oversizedExponent := int64(1<<31 + 1)
	if int64(int(oversizedExponent)) == oversizedExponent {
		tests = append(tests, testCase{
			name: "oversized exponent",
			key:  &rsa.PublicKey{N: key.N, E: int(oversizedExponent)},
		})
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			verifier, err := NewVerifier(tt.key, "https://issuer.example.com", []string{"orders-api"})
			if verifier != nil || err == nil {
				t.Fatalf("NewVerifier() = %v, %v, want nil verifier and non-nil error", verifier, err)
			}
		})
	}
}

func TestNewVerifierRejectsInvalidPolicy(t *testing.T) {
	key := &newTestRSAKey(t).PublicKey
	const issuer = "https://issuer.example.com"
	audiences := []string{"orders-api"}
	tests := []struct {
		name      string
		issuer    string
		audiences []string
	}{
		{name: "blank issuer", issuer: " \t", audiences: audiences},
		{name: "issuer with outer whitespace", issuer: issuer + " ", audiences: audiences},
		{name: "missing audiences", issuer: issuer},
		{name: "blank audience", issuer: issuer, audiences: []string{"orders-api", " \t"}},
		{name: "audience with outer whitespace", issuer: issuer, audiences: []string{"orders-api "}},
		{name: "duplicate audiences", issuer: issuer, audiences: []string{"orders-api", "orders-api"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			verifier, err := NewVerifier(key, tt.issuer, tt.audiences)
			if verifier != nil || err == nil {
				t.Fatalf("NewVerifier() = %v, %v, want nil verifier and non-nil error", verifier, err)
			}
		})
	}
}

func TestNewVerifierCopiesSettings(t *testing.T) {
	key := &newTestRSAKey(t).PublicKey
	const issuer = "https://issuer.example.com"
	wantAudiences := []string{"orders-api", "billing-api"}
	audiences := slices.Clone(wantAudiences)
	wantModulus := new(big.Int).Set(key.N)
	wantExponent := key.E

	verifier, err := NewVerifier(key, issuer, audiences)
	if err != nil {
		t.Fatalf("NewVerifier() error = %v", err)
	}
	if verifier == nil {
		t.Fatal("NewVerifier() returned a nil verifier")
	}

	key.N.SetInt64(3)
	key.E = 3
	audiences[0] = "different-api"

	if verifier.publicKey == nil || verifier.publicKey.N == nil ||
		verifier.publicKey.N.Cmp(wantModulus) != 0 || verifier.publicKey.E != wantExponent {
		t.Error("verifier did not retain the original public key")
	}
	if verifier.issuer != issuer || !slices.Equal(verifier.audiences, wantAudiences) {
		t.Errorf("verifier policy = (%q, %q), want (%q, %q)", verifier.issuer, verifier.audiences, issuer, wantAudiences)
	}
}

func TestVerifierVerify(t *testing.T) {
	key := newTestRSAKey(t)
	const issuer = "https://issuer.example.com"
	verifier, err := NewVerifier(&key.PublicKey, issuer, []string{"orders-api", "billing-api"})
	if err != nil {
		t.Fatalf("NewVerifier() error = %v", err)
	}

	now := time.Now()
	for _, tt := range []struct {
		name     string
		audience any
	}{
		{name: "single audience", audience: "billing-api"},
		{name: "one of several audiences matches", audience: []string{"other-api", "orders-api"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			claims := jwt.MapClaims{
				"iss": issuer,
				"sub": "user-42",
				"aud": tt.audience,
				"exp": now.Add(time.Hour).Unix(),
			}
			rawToken := signTestToken(t, jwt.SigningMethodRS256, claims, key)
			got, err := verifier.Verify(rawToken)
			if err != nil {
				t.Fatalf("Verify() error = %v", err)
			}
			if want := (VerifiedIdentity{Issuer: issuer, Subject: "user-42"}); got != want {
				t.Errorf("Verify() identity = %+v, want %+v", got, want)
			}
		})
	}
}

func TestVerifierRejectsInvalidTokens(t *testing.T) {
	key := newTestRSAKey(t)
	otherKey := newTestRSAKey(t)
	const issuer = "https://issuer.example.com"
	verifier, err := NewVerifier(&key.PublicKey, issuer, []string{"orders-api"})
	if err != nil {
		t.Fatalf("NewVerifier() error = %v", err)
	}
	now := time.Now()
	validClaims := jwt.RegisteredClaims{
		Issuer:    issuer,
		Subject:   "user-42",
		Audience:  jwt.ClaimStrings{"orders-api"},
		ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
		NotBefore: jwt.NewNumericDate(now.Add(-2 * time.Hour)),
	}

	for _, tt := range []struct {
		name   string
		change func(*jwt.RegisteredClaims)
	}{
		{name: "missing issuer", change: func(c *jwt.RegisteredClaims) { c.Issuer = "" }},
		{name: "wrong issuer", change: func(c *jwt.RegisteredClaims) { c.Issuer = "https://other.example.com" }},
		{name: "missing audience", change: func(c *jwt.RegisteredClaims) { c.Audience = nil }},
		{name: "wrong audience", change: func(c *jwt.RegisteredClaims) { c.Audience = jwt.ClaimStrings{"billing-api"} }},
		{name: "missing expiration", change: func(c *jwt.RegisteredClaims) { c.ExpiresAt = nil }},
		{name: "expired", change: func(c *jwt.RegisteredClaims) { c.ExpiresAt = jwt.NewNumericDate(now.Add(-time.Hour)) }},
		{
			name: "not yet valid",
			change: func(c *jwt.RegisteredClaims) {
				c.NotBefore = jwt.NewNumericDate(now.Add(30 * time.Minute))
			},
		},
		{name: "missing subject", change: func(c *jwt.RegisteredClaims) { c.Subject = "" }},
		{name: "blank subject", change: func(c *jwt.RegisteredClaims) { c.Subject = " \t" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			claims := validClaims
			tt.change(&claims)
			rawToken := signTestToken(t, jwt.SigningMethodRS256, claims, key)
			assertTokenRejected(t, verifier, rawToken)
		})
	}

	t.Run("wrong signing key", func(t *testing.T) {
		rawToken := signTestToken(t, jwt.SigningMethodRS256, validClaims, otherKey)
		assertTokenRejected(t, verifier, rawToken)
	})
	t.Run("unsupported signing algorithm", func(t *testing.T) {
		rawToken := signTestToken(t, jwt.SigningMethodRS512, validClaims, key)
		assertTokenRejected(t, verifier, rawToken)
	})
	t.Run("malformed token", func(t *testing.T) {
		assertTokenRejected(t, verifier, "malformed-jwt-input")
	})
}

func TestVerifierWithKeySource(t *testing.T) {
	const issuer = "https://issuer.example.com"
	const kid = "signing-key"
	key := newTestRSAKey(t)
	otherKey := newTestRSAKey(t)
	claims := jwt.RegisteredClaims{
		Issuer:    issuer,
		Subject:   "user-42",
		Audience:  jwt.ClaimStrings{"orders-api"},
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
	}
	tests := []struct {
		name       string
		headerKID  any
		sourceKey  *rsa.PublicKey
		found      bool
		wantLookup string
		wantOK     bool
	}{
		{name: "matching key", headerKID: kid, sourceKey: &key.PublicKey, found: true, wantLookup: kid, wantOK: true},
		{name: "missing kid"},
		{name: "non-string kid", headerKID: 42},
		{name: "blank kid", headerKID: " \t "},
		{name: "unknown kid", headerKID: "unknown", wantLookup: "unknown"},
		{name: "nil key on hit", headerKID: kid, found: true, wantLookup: kid},
		{name: "invalid key on hit", headerKID: kid, sourceKey: &rsa.PublicKey{}, found: true, wantLookup: kid},
		{name: "wrong signing key", headerKID: kid, sourceKey: &otherKey.PublicKey, found: true, wantLookup: kid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var lookups []string
			source := signingKeySourceFunc(func(id string) (*rsa.PublicKey, bool) {
				lookups = append(lookups, id)
				return tt.sourceKey, tt.found
			})
			verifier, err := NewVerifierWithKeySource(issuer, []string{"orders-api"}, source)
			if err != nil {
				t.Fatalf("NewVerifierWithKeySource() error = %v", err)
			}
			token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
			if tt.headerKID != nil {
				token.Header["kid"] = tt.headerKID
			}
			raw, err := token.SignedString(key)
			if err != nil {
				t.Fatalf("sign test JWT: %v", err)
			}
			if tt.wantOK {
				want := VerifiedIdentity{Issuer: issuer, Subject: claims.Subject}
				if got, err := verifier.Verify(raw); err != nil || got != want {
					t.Errorf("Verify() = %+v, %v; want %+v, nil", got, err, want)
				}
			} else {
				assertTokenRejected(t, verifier, raw)
			}
			var wantLookups []string
			if tt.wantLookup != "" {
				wantLookups = []string{tt.wantLookup}
			}
			if !slices.Equal(lookups, wantLookups) {
				t.Errorf("lookups = %q, want %q", lookups, wantLookups)
			}
		})
	}
}

type signingKeySourceFunc func(string) (*rsa.PublicKey, bool)

func (fn signingKeySourceFunc) Lookup(kid string) (*rsa.PublicKey, bool) {
	return fn(kid)
}

func TestVerifierRejectsUninitializedInstances(t *testing.T) {
	for _, tt := range []struct {
		name     string
		verifier *Verifier
	}{
		{name: "nil receiver"},
		{name: "zero value", verifier: &Verifier{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assertTokenRejected(t, tt.verifier, "")
		})
	}
}

func assertTokenRejected(t *testing.T, verifier *Verifier, rawToken string) {
	t.Helper()
	got, err := verifier.Verify(rawToken)
	if err == nil || (got != VerifiedIdentity{}) {
		t.Fatalf("Verify() = %+v, %v, want zero identity and non-nil error", got, err)
	}
	if rawToken != "" && strings.Contains(err.Error(), rawToken) {
		t.Error("Verify() error contains the raw token")
	}
}

func signTestToken(t *testing.T, method jwt.SigningMethod, claims jwt.Claims, key *rsa.PrivateKey) string {
	t.Helper()
	value, err := jwt.NewWithClaims(method, claims).SignedString(key)
	if err != nil {
		t.Fatalf("sign test JWT: %v", err)
	}
	return value
}

func newTestRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate test RSA key: %v", err)
	}
	return key
}
