package jwtauth

import (
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
)

type jwkSet struct {
	Keys []jwk `json:"keys"`
}

type jwk struct {
	KeyID         string   `json:"kid"`
	KeyType       string   `json:"kty"`
	Modulus       string   `json:"n"`
	Exponent      string   `json:"e"`
	Algorithm     string   `json:"alg"`
	Use           string   `json:"use"`
	KeyOperations []string `json:"key_ops"`
}

func (k jwk) allowsRS256Verification() bool {
	if k.KeyID == "" {
		return false
	}
	if k.KeyType != "RSA" {
		return false
	}
	if k.Use != "sig" && k.Use != "" {
		return false
	}
	if k.Algorithm != "RS256" && k.Algorithm != "" {
		return false
	}

	switch len(k.KeyOperations) {
	case 0:
		return k.KeyOperations == nil
	case 1:
		return k.KeyOperations[0] == "verify"
	case 2:
		return slices.Contains(k.KeyOperations, "sign") && slices.Contains(k.KeyOperations, "verify")
	default:
		return false
	}
}

func indexRS256Keys(keys []jwk) (map[string]*rsa.PublicKey, error) {
	keyMap := make(map[string]*rsa.PublicKey, len(keys))
	seenKids := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		if key.allowsRS256Verification() {
			if _, exists := seenKids[key.KeyID]; exists {
				return nil, fmt.Errorf("duplicate key ID %q in JWKS", key.KeyID)
			}
			seenKids[key.KeyID] = struct{}{}
			parsedKey, err := parseRSAPublicKey(key.Modulus, key.Exponent)
			if err != nil {
				return nil, fmt.Errorf("parse RSA public key %q: %w", key.KeyID, err)
			}
			if err := validateRS256PublicKey(parsedKey); err != nil {
				return nil, fmt.Errorf("validate RSA public key %q: %w", key.KeyID, err)
			}
			keyMap[key.KeyID] = parsedKey
		}
	}
	return keyMap, nil
}

func parseJWKS(jwksJSON []byte) ([]jwk, error) {
	var jwks jwkSet
	if err := json.Unmarshal(jwksJSON, &jwks); err != nil {
		return []jwk{}, fmt.Errorf("decode JWKS: %w", err)
	}
	if jwks.Keys == nil {
		return []jwk{}, errors.New("JWKS keys must be an array")
	}
	return jwks.Keys, nil
}

func parseRSAPublicKey(n, e string) (*rsa.PublicKey, error) {
	if strings.TrimSpace(n) == "" {
		return nil, errors.New("modulus is required")
	}
	if strings.TrimSpace(e) == "" {
		return nil, errors.New("exponent is required")
	}

	parsedNBytes, err := base64.RawURLEncoding.DecodeString(n)
	if err != nil {
		return nil, fmt.Errorf("decode RSA modulus (n): %w", err)
	}
	parsedEBytes, err := base64.RawURLEncoding.DecodeString(e)
	if err != nil {
		return nil, fmt.Errorf("decode RSA exponent (e): %w", err)
	}

	parsedE := new(big.Int)
	parsedE.SetBytes(parsedEBytes)
	if parsedE.BitLen() > 31 || parsedE.Sign() <= 0 {
		return nil, errors.New("RSA exponent (e) must be between 1 and 2147483647")
	}

	return &rsa.PublicKey{
		N: new(big.Int).SetBytes(parsedNBytes),
		E: int(parsedE.Int64()),
	}, nil
}
