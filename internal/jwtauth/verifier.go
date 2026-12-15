package jwtauth

import (
	"crypto/rsa"
	"errors"
	"math/big"
	"slices"
	"strings"

	"github.com/golang-jwt/jwt/v5"
)

// Verifier holds the trusted key and token policy for one JWT provider.
type Verifier struct {
	publicKey *rsa.PublicKey
	issuer    string
	audiences []string
}

// VerifiedIdentity identifies a subject within the namespace of its issuer.
type VerifiedIdentity struct {
	Issuer  string
	Subject string
}

// NewVerifier validates the settings for an RS256 provider and copies the
// public key and allowed audiences into the verifier.
func NewVerifier(
	publicKey *rsa.PublicKey,
	issuer string,
	audiences []string,
) (*Verifier, error) {
	if err := validateRS256PublicKey(publicKey); err != nil {
		return nil, err
	}
	if strings.TrimSpace(issuer) == "" {
		return nil, errors.New("issuer is required")
	}
	if strings.TrimSpace(issuer) != issuer {
		return nil, errors.New("issuer must not contain leading or trailing whitespace")
	}
	if len(audiences) == 0 {
		return nil, errors.New("audiences is required")
	}
	seenAudiences := make(map[string]struct{})
	for _, audience := range audiences {
		if _, exists := seenAudiences[audience]; exists {
			return nil, errors.New("audiences must not contain duplicates")
		}
		seenAudiences[audience] = struct{}{}
		if strings.TrimSpace(audience) == "" {
			return nil, errors.New("audiences must not contain empty strings")
		}
		if strings.TrimSpace(audience) != audience {
			return nil, errors.New("audiences must not contain leading or trailing whitespace")
		}
	}
	publicKeyClone := &rsa.PublicKey{
		N: new(big.Int).Set(publicKey.N),
		E: publicKey.E,
	}
	return &Verifier{
		publicKey: publicKeyClone,
		issuer:    issuer,
		audiences: slices.Clone(audiences),
	}, nil
}

// Verify validates a compact JWT against the policy set by NewVerifier and
// returns its issuer and subject. On failure, it returns a zero identity.
func (v *Verifier) Verify(rawToken string) (VerifiedIdentity, error) {
	if v == nil || v.publicKey == nil {
		return VerifiedIdentity{}, errors.New("verifier is not initialized")
	}
	claims := &jwt.RegisteredClaims{}
	_, err := jwt.ParseWithClaims(
		rawToken,
		claims,
		func(_ *jwt.Token) (any, error) {
			return v.publicKey, nil
		},
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithIssuer(v.issuer),
		jwt.WithAudience(v.audiences...),
		jwt.WithExpirationRequired(),
	)
	if err != nil {
		return VerifiedIdentity{}, errors.New("invalid JWT")
	}
	if strings.TrimSpace(claims.Subject) == "" {
		return VerifiedIdentity{}, errors.New("subject must not be empty")
	}
	return VerifiedIdentity{
		Issuer:  v.issuer,
		Subject: claims.Subject,
	}, nil
}

func validateRS256PublicKey(key *rsa.PublicKey) error {
	if key == nil {
		return errors.New("public key is required")
	}
	if key.N == nil || key.N.BitLen() < 2048 || key.N.Bit(0) == 0 || key.N.Sign() <= 0 {
		return errors.New("public key is invalid")
	}
	if key.E < 2 || key.E > 1<<31-1 || key.E%2 == 0 {
		return errors.New("public key is invalid")
	}
	return nil
}
