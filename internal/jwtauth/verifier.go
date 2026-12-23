package jwtauth

import (
	"crypto/rsa"
	"errors"
	"math/big"
	"slices"
	"strings"

	"github.com/golang-jwt/jwt/v5"
)

// Verifier holds the signing key settings and token policy for one JWT provider.
type Verifier struct {
	publicKey *rsa.PublicKey
	issuer    string
	audiences []string
	keySource SigningKeySource
}

// VerifiedIdentity identifies a subject within the namespace of its issuer.
type VerifiedIdentity struct {
	Issuer  string
	Subject string
}

// SigningKeySource looks up a trusted signing key by its exact key ID.
// Implementations must be safe for concurrent use and must not perform network I/O.
type SigningKeySource interface {
	Lookup(kid string) (*rsa.PublicKey, bool)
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
	if err := validateIssuerAndAudiences(issuer, audiences); err != nil {
		return nil, err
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

// NewVerifierWithKeySource creates an RS256 verifier that selects a key by kid.
func NewVerifierWithKeySource(
	issuer string,
	audiences []string,
	signingKeySource SigningKeySource,
) (*Verifier, error) {
	if signingKeySource == nil {
		return nil, errors.New("signing key source was not provided")
	}
	if err := validateIssuerAndAudiences(issuer, audiences); err != nil {
		return nil, err
	}
	return &Verifier{
		issuer:    issuer,
		audiences: slices.Clone(audiences),
		keySource: signingKeySource,
	}, nil
}

// Verify validates a compact JWT against the configured policy and returns its
// issuer and subject. On failure, it returns a zero identity.
func (v *Verifier) Verify(rawToken string) (VerifiedIdentity, error) {
	if v == nil || (v.publicKey == nil && v.keySource == nil) {
		return VerifiedIdentity{}, errors.New("verifier is not initialized")
	}
	claims := &jwt.RegisteredClaims{}
	_, err := jwt.ParseWithClaims(
		rawToken,
		claims,
		func(token *jwt.Token) (any, error) {
			if v.keySource != nil {
				kid, ok := token.Header["kid"].(string)
				if !ok {
					return nil, errors.New("kid from token header must be string")
				}
				if strings.TrimSpace(kid) == "" {
					return nil, errors.New("kid from token header must be not empty")
				}
				key, exists := v.keySource.Lookup(kid)
				if !exists {
					return nil, errors.New("public key with id from token header doesn't exist")
				}
				if err := validateRS256PublicKey(key); err != nil {
					return nil, err
				}
				return key, nil
			}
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

func validateIssuerAndAudiences(issuer string, audiences []string) error {
	if strings.TrimSpace(issuer) == "" {
		return errors.New("issuer is required")
	}
	if strings.TrimSpace(issuer) != issuer {
		return errors.New("issuer must not contain leading or trailing whitespace")
	}
	if len(audiences) == 0 {
		return errors.New("audiences is required")
	}
	seenAudiences := make(map[string]struct{})
	for _, audience := range audiences {
		if _, exists := seenAudiences[audience]; exists {
			return errors.New("audiences must not contain duplicates")
		}
		seenAudiences[audience] = struct{}{}
		if strings.TrimSpace(audience) == "" {
			return errors.New("audiences must not contain empty strings")
		}
		if strings.TrimSpace(audience) != audience {
			return errors.New("audiences must not contain leading or trailing whitespace")
		}
	}
	return nil
}
