package config

import (
	"crypto/sha256"
	"reflect"
	"strings"
	"testing"
)

func TestValidateAuthentication(t *testing.T) {
	tests := []struct {
		name        string
		config      fileConfig
		wantMessage string
	}{
		{
			name: "no authentication configured",
			config: fileConfig{
				Routes: []RouteConfig{{Name: "public"}},
			},
		},
		{
			name:   "valid API key authentication",
			config: validAuthenticationFileConfig(),
		},
		{
			name: "empty credential name",
			config: fileConfig{
				APIKeys: map[string]APIKeyCredentialConfig{
					" ": {ValueEnv: "DEVGATE_API_KEY"},
				},
			},
			wantMessage: "credential name must not be empty",
		},
		{
			name: "credential name with surrounding whitespace",
			config: fileConfig{
				APIKeys: map[string]APIKeyCredentialConfig{
					" internal-service": {ValueEnv: "DEVGATE_API_KEY"},
				},
			},
			wantMessage: "must not have leading or trailing whitespace",
		},
		{
			name: "empty environment variable name",
			config: fileConfig{
				APIKeys: map[string]APIKeyCredentialConfig{
					"internal-service": {},
				},
			},
			wantMessage: `environment variable name for API key "internal-service" must not be empty`,
		},
		{
			name: "environment variable name with surrounding whitespace",
			config: fileConfig{
				APIKeys: map[string]APIKeyCredentialConfig{
					"internal-service": {ValueEnv: "DEVGATE_API_KEY "},
				},
			},
			wantMessage: "must not have leading or trailing whitespace",
		},
		{
			name: "environment variable name without prefix",
			config: fileConfig{
				APIKeys: map[string]APIKeyCredentialConfig{
					"internal-service": {ValueEnv: "API_KEY"},
				},
			},
			wantMessage: "must start with DEVGATE_ prefix",
		},
		{
			name: "authentication without a mechanism",
			config: fileConfig{
				Routes: []RouteConfig{
					{Name: "users", Authentication: &AuthenticationConfig{}},
				},
			},
			wantMessage: `api key and jwt of route "users" is not provided`,
		},
		{
			name: "empty API key header",
			config: authenticationFileConfigWithPolicy(
				APIKeyAuthenticationConfig{Credentials: []string{"internal-service"}},
			),
			wantMessage: `api key header of route "users" must not be empty`,
		},
		{
			name: "invalid API key header",
			config: authenticationFileConfigWithPolicy(
				APIKeyAuthenticationConfig{
					Header:      "Bad Header",
					Credentials: []string{"internal-service"},
				},
			),
			wantMessage: `api key header of route "users" must be valid`,
		},
		{
			name: "no allowed credentials",
			config: authenticationFileConfigWithPolicy(
				APIKeyAuthenticationConfig{Header: "X-API-Key"},
			),
			wantMessage: `api key credentials of route "users" must not be empty`,
		},
		{
			name: "empty allowed credential",
			config: authenticationFileConfigWithPolicy(
				APIKeyAuthenticationConfig{
					Header:      "X-API-Key",
					Credentials: []string{" "},
				},
			),
			wantMessage: `credential of route "users" must not be empty`,
		},
		{
			name: "allowed credential with surrounding whitespace",
			config: authenticationFileConfigWithPolicy(
				APIKeyAuthenticationConfig{
					Header:      "X-API-Key",
					Credentials: []string{"internal-service "},
				},
			),
			wantMessage: "must not have leading or trailing whitespace",
		},
		{
			name: "duplicate allowed credential",
			config: authenticationFileConfigWithPolicy(
				APIKeyAuthenticationConfig{
					Header: "X-API-Key",
					Credentials: []string{
						"internal-service",
						"internal-service",
					},
				},
			),
			wantMessage: `credential "internal-service" of route "users" is duplicated`,
		},
		{
			name: "unknown allowed credential",
			config: authenticationFileConfigWithPolicy(
				APIKeyAuthenticationConfig{
					Header:      "X-API-Key",
					Credentials: []string{"partner-service"},
				},
			),
			wantMessage: `credential "partner-service" of route "users" must be in api_keys config`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.validateAuthentication()
			if tt.wantMessage == "" {
				if err != nil {
					t.Fatalf("validateAuthentication() error = %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("validateAuthentication() error = nil, want validation error")
			}
			if !strings.Contains(err.Error(), tt.wantMessage) {
				t.Errorf(
					"validateAuthentication() error = %q, want context %q",
					err,
					tt.wantMessage,
				)
			}
		})
	}
}

func TestValidateJWTAuthentication(t *testing.T) {
	const providerName = "company-sso"
	tests := []struct {
		name        string
		providerRef string
		apiKey      *APIKeyAuthenticationConfig
		wantMessage string
	}{
		{
			name:        "known provider",
			providerRef: providerName,
		},
		{
			name:        "API key and JWT selected together",
			providerRef: providerName,
			apiKey: &APIKeyAuthenticationConfig{
				Header:      "X-API-Key",
				Credentials: []string{"internal-service"},
			},
			wantMessage: `api key and jwt of route "users" cannot be provided at the same time`,
		},
		{
			name:        "blank provider reference",
			providerRef: " \t ",
			wantMessage: `jwt provider of route "users" must not be empty`,
		},
		{
			name:        "padded provider reference",
			providerRef: " company-sso ",
			wantMessage: `jwt provider " company-sso " of route "users" must not have leading or trailing whitespace`,
		},
		{
			name:        "unknown provider",
			providerRef: "unknown-sso",
			wantMessage: `jwt provider "unknown-sso" of route "users" must be in jwt_providers config`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validAuthenticationFileConfig()
			cfg.JWTProviders = map[string]JWTProviderConfig{
				providerName: jwtProviderConfigForTest("devgate-api"),
			}
			cfg.Routes[0].Authentication = &AuthenticationConfig{
				APIKey: tt.apiKey,
				JWT:    &JWTAuthenticationConfig{Provider: tt.providerRef},
			}
			err := cfg.validateAuthentication()
			if tt.wantMessage == "" {
				if err != nil {
					t.Fatalf("validateAuthentication() error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantMessage) {
				t.Errorf("validateAuthentication() error = %v, want error containing %q", err, tt.wantMessage)
			}
		})
	}
}

func TestValidateJWTProviderDefinitionsWithoutRoutes(t *testing.T) {
	tests := []struct {
		name        string
		providers   map[string]JWTProviderConfig
		wantMessage string
	}{
		{
			name: "same audience is allowed across providers",
			providers: map[string]JWTProviderConfig{
				"company-sso": jwtProviderConfigForTest("devgate-api", "orders-api"),
				"partner-sso": jwtProviderConfigForTest("devgate-api"),
			},
		},
		{
			name: "blank provider name",
			providers: map[string]JWTProviderConfig{
				" ": jwtProviderConfigForTest("devgate-api"),
			},
			wantMessage: `name " " of jwt provider must not be empty`,
		},
		{
			name: "padded provider name",
			providers: map[string]JWTProviderConfig{
				" company-sso ": jwtProviderConfigForTest("devgate-api"),
			},
			wantMessage: `name " company-sso " of jwt provider must not have leading or trailing whitespace`,
		},
		{
			name: "empty audiences",
			providers: map[string]JWTProviderConfig{
				"company-sso": jwtProviderConfigForTest(),
			},
			wantMessage: `audiences of jwt provider "company-sso" must not be empty`,
		},
		{
			name: "blank audience",
			providers: map[string]JWTProviderConfig{
				"company-sso": jwtProviderConfigForTest("devgate-api", " "),
			},
			wantMessage: `audience of jwt provider "company-sso" must not be empty`,
		},
		{
			name: "padded audience",
			providers: map[string]JWTProviderConfig{
				"company-sso": jwtProviderConfigForTest("devgate-api "),
			},
			wantMessage: `audience "devgate-api " of jwt provider "company-sso" must not have leading or trailing whitespace`,
		},
		{
			name: "duplicate audience reports the invalid provider",
			providers: map[string]JWTProviderConfig{
				"company-sso": jwtProviderConfigForTest("devgate-api"),
				"partner-sso": jwtProviderConfigForTest("devgate-api", "orders-api", "devgate-api"),
			},
			wantMessage: `audience "devgate-api" of jwt provider "partner-sso" is duplicated`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := fileConfig{JWTProviders: tt.providers}
			err := cfg.validateAuthentication()
			if tt.wantMessage == "" {
				if err != nil {
					t.Fatalf("validateAuthentication() error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantMessage) {
				t.Errorf("validateAuthentication() error = %v, want error containing %q", err, tt.wantMessage)
			}
		})
	}
}

func TestValidateJWTProviderIssuer(t *testing.T) {
	const name = "partner-sso"
	tests := []struct {
		name        string
		issuer      string
		wantMessage string
	}{
		{name: "plain identifier", issuer: "partner-idp"},
		{name: "URL preserved verbatim", issuer: "https://identity.example.com/Partner/"},
		{
			name:        "missing issuer",
			wantMessage: `issuer of jwt provider "partner-sso" must not be empty`,
		},
		{
			name:        "blank issuer",
			issuer:      " \t ",
			wantMessage: `issuer of jwt provider "partner-sso" must not be empty`,
		},
		{
			name:        "leading whitespace",
			issuer:      " partner-idp",
			wantMessage: `issuer " partner-idp" of jwt provider "partner-sso" must not have leading or trailing whitespace`,
		},
		{
			name:        "trailing whitespace",
			issuer:      "partner-idp ",
			wantMessage: `issuer "partner-idp " of jwt provider "partner-sso" must not have leading or trailing whitespace`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider := jwtProviderConfigForTest("devgate-api")
			provider.Issuer = tt.issuer
			cfg := fileConfig{JWTProviders: map[string]JWTProviderConfig{name: provider}}

			err := cfg.validateAuthentication()
			if tt.wantMessage != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantMessage) {
					t.Errorf("validateAuthentication() error = %v, want error containing %q", err, tt.wantMessage)
				}
				return
			}
			if err != nil {
				t.Fatalf("validateAuthentication() error = %v, want nil", err)
			}
			if got := cfg.JWTProviders[name].Issuer; got != tt.issuer {
				t.Errorf("issuer after validation = %q, want %q", got, tt.issuer)
			}
		})
	}
}

func TestValidateJWTProviderJWKSURL(t *testing.T) {
	const providerName = "company-sso"
	const secret = "test-password"
	tests := []struct {
		name       string
		jwksURL    string
		wantReason string
	}{
		{name: "HTTPS endpoint", jwksURL: "https://identity.example.com:443/keys"},
		{name: "escaped hash in path", jwksURL: "https://identity.example.com/keys%23current"},
		{name: "missing URL", wantReason: "must not be empty"},
		{name: "blank URL", jwksURL: " \t ", wantReason: "must not be empty"},
		{
			name:       "padded URL",
			jwksURL:    " https://identity.example.com/keys ",
			wantReason: "must not have leading or trailing whitespace",
		},
		{
			name:       "parse error with credentials",
			jwksURL:    "https://user:" + secret + "@identity.example.com/%zz",
			wantReason: "is invalid",
		},
		{
			name:       "plaintext HTTP",
			jwksURL:    "http://identity.example.com/keys",
			wantReason: "must use https scheme",
		},
		{name: "relative path", jwksURL: "/keys", wantReason: "must use https scheme"},
		{name: "missing hostname", jwksURL: "https://:443/keys", wantReason: "must have a host"},
		{
			name:       "username",
			jwksURL:    "https://user@identity.example.com/keys",
			wantReason: "must not have user info",
		},
		{
			name:       "username and password",
			jwksURL:    "https://user:" + secret + "@identity.example.com/keys",
			wantReason: "must not have user info",
		},
		{
			name:       "nonempty fragment",
			jwksURL:    "https://identity.example.com/keys#current",
			wantReason: "must not have a fragment",
		},
		{
			name:       "empty fragment",
			jwksURL:    "https://identity.example.com/keys#",
			wantReason: "must not have a fragment",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider := jwtProviderConfigForTest("devgate-api")
			provider.JWKSURL = tt.jwksURL
			cfg := fileConfig{JWTProviders: map[string]JWTProviderConfig{providerName: provider}}

			err := cfg.validateAuthentication()
			if tt.wantReason == "" {
				if err != nil {
					t.Fatalf("validateAuthentication() error = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatal("validateAuthentication() error = nil, want JWKS URL error")
			}
			message := err.Error()
			if strings.Contains(message, secret) {
				t.Fatal("JWKS URL error contains the configured password")
			}
			if !strings.Contains(message, providerName) || !strings.Contains(message, tt.wantReason) {
				t.Errorf("validateAuthentication() error = %q, want provider %q and reason %q",
					message, providerName, tt.wantReason)
			}
		})
	}
}

func TestValidateJWTProviderAlgorithms(t *testing.T) {
	const providerName = "company-sso"
	tests := []struct {
		name       string
		algorithms []string
		wantError  bool
	}{
		{name: "RS256", algorithms: []string{"RS256"}},
		{name: "missing list", wantError: true},
		{name: "empty list", algorithms: []string{}, wantError: true},
		{name: "unsupported algorithm", algorithms: []string{"HS256"}, wantError: true},
		{name: "wrong case", algorithms: []string{"rs256"}, wantError: true},
		{name: "padded algorithm", algorithms: []string{"RS256 "}, wantError: true},
		{name: "repeated RS256", algorithms: []string{"RS256", "RS256"}, wantError: true},
		{name: "RS256 and an unsupported algorithm", algorithms: []string{"RS256", "ES256"}, wantError: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider := jwtProviderConfigForTest("devgate-api")
			provider.Algorithms = tt.algorithms
			cfg := fileConfig{JWTProviders: map[string]JWTProviderConfig{providerName: provider}}

			err := cfg.validateAuthentication()
			if !tt.wantError {
				if err != nil {
					t.Fatalf("validateAuthentication() error = %v, want nil", err)
				}
				return
			}
			const want = `algorithms of jwt provider "company-sso" must contain only RS256`
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("validateAuthentication() error = %v, want error containing %q", err, want)
			}
		})
	}
}

func jwtProviderConfigForTest(audiences ...string) JWTProviderConfig {
	return JWTProviderConfig{
		Issuer:     "https://identity.example.com/",
		Audiences:  audiences,
		JWKSURL:    "https://identity.example.com/.well-known/jwks.json",
		Algorithms: []string{"RS256"},
	}
}

func TestLoadRejectsInvalidAuthentication(t *testing.T) {
	clearConfigEnv(t)
	configPath := writeConfigFile(t, `
api_keys:
  internal-service:
    value_env: API_KEY
routes:
  - name: users
    path_prefix: /users
    upstream_url: http://users-service:8080
`)
	t.Setenv(envConfigFile, configPath)

	got, err := Load()
	if err == nil {
		t.Fatal("Load() error = nil, want authentication validation error")
	}
	assertZeroConfig(t, got)
	if !strings.Contains(err.Error(), "validate route configuration") {
		t.Errorf("Load() error = %q, want route validation context", err)
	}
	if !strings.Contains(err.Error(), "must start with DEVGATE_ prefix") {
		t.Errorf("Load() error = %q, want API key validation context", err)
	}
}

func TestResolveAPIKeys(t *testing.T) {
	definitions := map[string]APIKeyCredentialConfig{
		"internal-service": {ValueEnv: "DEVGATE_API_KEY_INTERNAL_SERVICE"},
		"partner-service":  {ValueEnv: "DEVGATE_API_KEY_PARTNER_SERVICE"},
	}
	values := map[string]string{
		"DEVGATE_API_KEY_INTERNAL_SERVICE": "internal-secret",
		"DEVGATE_API_KEY_PARTNER_SERVICE":  "partner-secret",
	}
	lookupEnv := func(name string) (string, bool) {
		value, exists := values[name]
		return value, exists
	}

	got, err := resolveAPIKeys(definitions, lookupEnv)
	if err != nil {
		t.Fatalf("resolveAPIKeys() error = %v", err)
	}
	want := map[string]APIKeyDigest{
		"internal-service": APIKeyDigest(sha256.Sum256([]byte("internal-secret"))),
		"partner-service":  APIKeyDigest(sha256.Sum256([]byte("partner-secret"))),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("resolveAPIKeys() = %x, want %x", got, want)
	}
}

func TestResolveAPIKeysWithoutDefinitionsReturnsNil(t *testing.T) {
	got, err := resolveAPIKeys(nil, func(string) (string, bool) {
		t.Fatal("lookupEnv() called without API key definitions")
		return "", false
	})
	if err != nil {
		t.Fatalf("resolveAPIKeys() error = %v", err)
	}
	if got != nil {
		t.Errorf("resolveAPIKeys() = %v, want nil", got)
	}
}

func TestResolveAPIKeysRejectsInvalidSecrets(t *testing.T) {
	tests := []struct {
		name        string
		definitions map[string]APIKeyCredentialConfig
		values      map[string]string
		wantMessage string
		secret      string
	}{
		{
			name: "missing environment variable",
			definitions: map[string]APIKeyCredentialConfig{
				"internal-service": {ValueEnv: "DEVGATE_API_KEY_INTERNAL_SERVICE"},
			},
			wantMessage: `environment value of api key "internal-service" was not defined`,
		},
		{
			name: "empty secret",
			definitions: map[string]APIKeyCredentialConfig{
				"internal-service": {ValueEnv: "DEVGATE_API_KEY_INTERNAL_SERVICE"},
			},
			values: map[string]string{
				"DEVGATE_API_KEY_INTERNAL_SERVICE": "",
			},
			wantMessage: `environment value of api key "internal-service" must not be empty`,
		},
		{
			name: "secret with surrounding whitespace",
			definitions: map[string]APIKeyCredentialConfig{
				"internal-service": {ValueEnv: "DEVGATE_API_KEY_INTERNAL_SERVICE"},
			},
			values: map[string]string{
				"DEVGATE_API_KEY_INTERNAL_SERVICE": " secret-value ",
			},
			wantMessage: "must not have leading or trailing whitespace",
			secret:      " secret-value ",
		},
		{
			name: "invalid header value",
			definitions: map[string]APIKeyCredentialConfig{
				"internal-service": {ValueEnv: "DEVGATE_API_KEY_INTERNAL_SERVICE"},
			},
			values: map[string]string{
				"DEVGATE_API_KEY_INTERNAL_SERVICE": "secret\r\ninjected",
			},
			wantMessage: "header value of api key",
			secret:      "secret\r\ninjected",
		},
		{
			name: "duplicate secret",
			definitions: map[string]APIKeyCredentialConfig{
				"internal-service": {ValueEnv: "DEVGATE_API_KEY_INTERNAL_SERVICE"},
				"partner-service":  {ValueEnv: "DEVGATE_API_KEY_PARTNER_SERVICE"},
			},
			values: map[string]string{
				"DEVGATE_API_KEY_INTERNAL_SERVICE": "shared-secret",
				"DEVGATE_API_KEY_PARTNER_SERVICE":  "shared-secret",
			},
			wantMessage: "resolve to the same secret",
			secret:      "shared-secret",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lookupEnv := func(name string) (string, bool) {
				value, exists := tt.values[name]
				return value, exists
			}

			got, err := resolveAPIKeys(tt.definitions, lookupEnv)
			if err == nil {
				t.Fatal("resolveAPIKeys() error = nil, want validation error")
			}
			if got != nil {
				t.Errorf("resolveAPIKeys() = %v, want nil", got)
			}
			if !strings.Contains(err.Error(), tt.wantMessage) {
				t.Errorf(
					"resolveAPIKeys() error = %q, want context %q",
					err,
					tt.wantMessage,
				)
			}
			if tt.secret != "" && strings.Contains(err.Error(), tt.secret) {
				t.Errorf("resolveAPIKeys() error contains API key secret")
			}
		})
	}
}

func validAuthenticationFileConfig() fileConfig {
	return authenticationFileConfigWithPolicy(APIKeyAuthenticationConfig{
		Header:      "X-API-Key",
		Credentials: []string{"internal-service"},
	})
}

func authenticationFileConfigWithPolicy(policy APIKeyAuthenticationConfig) fileConfig {
	return fileConfig{
		APIKeys: map[string]APIKeyCredentialConfig{
			"internal-service": {ValueEnv: "DEVGATE_API_KEY_INTERNAL_SERVICE"},
		},
		Routes: []RouteConfig{
			{
				Name: "users",
				Authentication: &AuthenticationConfig{
					APIKey: &policy,
				},
			},
		},
	}
}
