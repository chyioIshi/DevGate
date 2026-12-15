package jwtauth

import (
	"crypto/rsa"
	"encoding/base64"
	"math/big"
	"reflect"
	"strings"
	"testing"
)

func TestParseJWKS(t *testing.T) {
	for _, tt := range []struct {
		name string
		json string
		want []jwk
	}{
		{
			name: "maps fields from each key",
			json: `{"keys":[{"kid":"first","kty":"RSA","n":"-_8","e":"AQAB"},` +
				`{"kid":"second","kty":"RSA","n":"-w","e":"Aw"}]}`,
			want: []jwk{
				{KeyID: "first", KeyType: "RSA", Modulus: "-_8", Exponent: "AQAB"},
				{KeyID: "second", KeyType: "RSA", Modulus: "-w", Exponent: "Aw"},
			},
		},
		{name: "empty array", json: `{"keys":[]}`, want: []jwk{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseJWKS([]byte(tt.json))
			if err != nil {
				t.Fatalf("parseJWKS() error = %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("parseJWKS() keys = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseJWKSRejectsInvalidDocument(t *testing.T) {
	for _, tt := range []struct {
		name    string
		json    string
		wantErr string
	}{
		{name: "malformed JSON", json: `{"keys":[`, wantErr: "decode JWKS"},
		{name: "missing keys", json: `{}`, wantErr: "keys must be an array"},
		{name: "null keys", json: `{"keys":null}`, wantErr: "keys must be an array"},
		{name: "non-array keys", json: `{"keys":{}}`, wantErr: "decode JWKS"},
		{name: "non-string key ID", json: `{"keys":[{"kid":42}]}`, wantErr: "decode JWKS"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			keys, err := parseJWKS([]byte(tt.json))
			if err == nil || len(keys) != 0 {
				t.Fatalf("parseJWKS() = %v, %v, want no keys and a non-nil error", keys, err)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("parseJWKS() error = %q, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestJWKAllowsRS256Verification(t *testing.T) {
	for _, tt := range []struct {
		name string
		key  string
		want bool
	}{
		{name: "no optional metadata", key: `{"kid":"key-1","kty":"RSA"}`, want: true},
		{
			name: "explicit verification metadata",
			key:  `{"kid":"key-1","kty":"RSA","alg":"RS256","use":"sig","key_ops":["verify"]}`,
			want: true,
		},
		{name: "sign and verify", key: `{"kid":"key-1","kty":"RSA","key_ops":["sign","verify"]}`, want: true},
		{name: "verify and sign", key: `{"kid":"key-1","kty":"RSA","key_ops":["verify","sign"]}`, want: true},
		{name: "missing key ID", key: `{"kty":"RSA"}`},
		{name: "different key type", key: `{"kid":"key-1","kty":"EC"}`},
		{name: "different algorithm", key: `{"kid":"key-1","kty":"RSA","alg":"RS512"}`},
		{name: "encryption use", key: `{"kid":"key-1","kty":"RSA","use":"enc"}`},
		{name: "empty operations", key: `{"kid":"key-1","kty":"RSA","key_ops":[]}`},
		{name: "sign only", key: `{"kid":"key-1","kty":"RSA","key_ops":["sign"]}`},
		{name: "verify and encrypt", key: `{"kid":"key-1","kty":"RSA","key_ops":["verify","encrypt"]}`},
		{name: "duplicate verify", key: `{"kid":"key-1","kty":"RSA","key_ops":["verify","verify"]}`},
		{
			name: "extra operation",
			key:  `{"kid":"key-1","kty":"RSA","key_ops":["sign","verify","encrypt"]}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			keys, err := parseJWKS([]byte(`{"keys":[` + tt.key + `]}`))
			if err != nil || len(keys) != 1 {
				t.Fatalf("parseJWKS() = %v, %v, want one key and no error", keys, err)
			}
			if got := keys[0].allowsRS256Verification(); got != tt.want {
				t.Errorf("allowsRS256Verification() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIndexRS256Keys(t *testing.T) {
	first := &newTestRSAKey(t).PublicKey
	second := &newTestRSAKey(t).PublicKey
	keys := []jwk{
		encodeTestRSAJWK("Key-1", first),
		encodeTestRSAJWK("key-1", second),
		{KeyID: "Key-1", KeyType: "RSA", Use: "enc"},
		{KeyID: "ec-key", KeyType: "EC"},
		{KeyType: "RSA"},
	}
	got, err := indexRS256Keys(keys)
	if err != nil {
		t.Fatalf("indexRS256Keys() error = %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("indexRS256Keys() returned %d keys, want 2", len(got))
	}
	for id, want := range map[string]*rsa.PublicKey{"Key-1": first, "key-1": second} {
		key := got[id]
		if key == nil || key.N == nil || key.N.Cmp(want.N) != 0 || key.E != want.E {
			t.Errorf("indexed key %q = %v, want %v", id, key, want)
		}
	}
}

func TestIndexRS256KeysAllowsEmptyResult(t *testing.T) {
	for _, tt := range []struct {
		name string
		keys []jwk
	}{
		{name: "empty set", keys: []jwk{}},
		{name: "no eligible keys", keys: []jwk{{KeyID: "encryption-key", KeyType: "RSA", Use: "enc"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := indexRS256Keys(tt.keys)
			if err != nil || got == nil || len(got) != 0 {
				t.Fatalf("indexRS256Keys() = %v, %v, want an empty map and no error", got, err)
			}
		})
	}
}

func TestIndexRS256KeysRejectsInvalidSet(t *testing.T) {
	first := encodeTestRSAJWK("key-1", &newTestRSAKey(t).PublicKey)
	for _, tt := range []struct {
		name    string
		second  jwk
		wantErr string
	}{
		{
			name:    "duplicate eligible ID",
			second:  first,
			wantErr: "duplicate key ID",
		},
		{
			name:    "invalid eligible modulus",
			second:  jwk{KeyID: "key-2", KeyType: "RSA", Modulus: "+/8", Exponent: "AQAB"},
			wantErr: "decode RSA modulus (n)",
		},
		{
			name:    "short modulus",
			second:  jwk{KeyID: "key-2", KeyType: "RSA", Modulus: "-_8", Exponent: "AQAB"},
			wantErr: "validate RSA public key",
		},
		{
			name:    "even exponent",
			second:  jwk{KeyID: "key-2", KeyType: "RSA", Modulus: first.Modulus, Exponent: "Ag"},
			wantErr: "validate RSA public key",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := indexRS256Keys([]jwk{first, tt.second})
			if got != nil || err == nil {
				t.Fatalf("indexRS256Keys() = %v, %v, want no partial index and a non-nil error", got, err)
			}
			if !strings.Contains(err.Error(), tt.second.KeyID) || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("indexRS256Keys() error = %q, want key ID %q and %q", err, tt.second.KeyID, tt.wantErr)
			}
		})
	}
}

func encodeTestRSAJWK(id string, key *rsa.PublicKey) jwk {
	return jwk{
		KeyID:    id,
		KeyType:  "RSA",
		Modulus:  base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		Exponent: base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}
}

func TestParseRSAPublicKey(t *testing.T) {
	// This small modulus exercises decoding only. NewVerifier checks RSA key size.
	for _, tt := range []struct {
		name     string
		exponent string
		wantE    int
	}{
		{name: "common exponent", exponent: "AQAB", wantE: 65537},
		{name: "maximum exponent", exponent: "f____w", wantE: 1<<31 - 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			key, err := parseRSAPublicKey("-_8", tt.exponent)
			if err != nil {
				t.Fatalf("parseRSAPublicKey() error = %v", err)
			}
			if key == nil || key.N == nil {
				t.Fatal("parseRSAPublicKey() returned no modulus")
			}
			if wantN := big.NewInt(0xfbff); key.N.Cmp(wantN) != 0 || key.E != tt.wantE {
				t.Errorf("parseRSAPublicKey() = N %v, E %d, want N %v, E %d", key.N, key.E, wantN, tt.wantE)
			}
		})
	}
}

func TestParseRSAPublicKeyRejectsInvalidFields(t *testing.T) {
	const modulus, exponent = "-_8", "AQAB"
	const exponentRange = "exponent (e) must be between 1 and 2147483647"
	for _, tt := range []struct {
		name    string
		n, e    string
		wantErr string
	}{
		{name: "missing modulus", e: exponent, wantErr: "modulus is required"},
		{name: "missing exponent", n: modulus, wantErr: "exponent is required"},
		{name: "standard base64 modulus", n: "+/8", e: exponent, wantErr: "decode RSA modulus (n)"},
		{name: "padded exponent", n: modulus, e: "Aw==", wantErr: "decode RSA exponent (e)"},
		{name: "zero exponent", n: modulus, e: "AA", wantErr: exponentRange},
		{name: "exponent just above limit", n: modulus, e: "gAAAAA", wantErr: exponentRange},
		{name: "exponent above 64 bits", n: modulus, e: "AQAAAAAAAAAB", wantErr: exponentRange},
	} {
		t.Run(tt.name, func(t *testing.T) {
			key, err := parseRSAPublicKey(tt.n, tt.e)
			if key != nil || err == nil {
				t.Fatalf("parseRSAPublicKey() = %v, %v, want nil key and non-nil error", key, err)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("parseRSAPublicKey() error = %q, want %q", err, tt.wantErr)
			}
		})
	}
}
