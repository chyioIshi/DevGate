package config

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"golang.org/x/net/http/httpguts"
)

// APIKeyDigest is the SHA-256 digest of an API-key secret retained at runtime.
type APIKeyDigest [sha256.Size]byte

func (c fileConfig) validateAuthentication() error {
	for keyName, keyValue := range c.APIKeys {
		if strings.TrimSpace(keyName) == "" {
			return errors.New("credential name must not be empty")
		}
		if keyName != strings.TrimSpace(keyName) {
			return fmt.Errorf(
				"credential name %q must not have leading or trailing whitespace",
				keyName,
			)
		}
		if strings.TrimSpace(keyValue.ValueEnv) == "" {
			return fmt.Errorf(
				"environment variable name for API key %q must not be empty",
				keyName,
			)
		}
		if keyValue.ValueEnv != strings.TrimSpace(keyValue.ValueEnv) {
			return fmt.Errorf(
				"environment variable name for API key %q must not have leading or trailing whitespace",
				keyName,
			)
		}
		if !strings.HasPrefix(keyValue.ValueEnv, "DEVGATE_") {
			return fmt.Errorf(
				"environment variable name for API key %q must start with DEVGATE_ prefix",
				keyName,
			)
		}
	}

	for name, provider := range c.JWTProviders {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf(
				"name %q of jwt provider must not be empty",
				name,
			)
		}
		if strings.TrimSpace(name) != name {
			return fmt.Errorf(
				"name %q of jwt provider must not have leading or trailing whitespace",
				name,
			)
		}
		if strings.TrimSpace(provider.Issuer) == "" {
			return fmt.Errorf(
				"issuer of jwt provider %q must not be empty",
				name,
			)
		}
		if strings.TrimSpace(provider.Issuer) != provider.Issuer {
			return fmt.Errorf(
				"issuer %q of jwt provider %q must not have leading or trailing whitespace",
				provider.Issuer,
				name,
			)
		}
		if strings.TrimSpace(provider.JWKSURL) == "" {
			return fmt.Errorf(
				"jwks url of jwt provider %q must not be empty",
				name,
			)
		}
		if strings.TrimSpace(provider.JWKSURL) != provider.JWKSURL {
			return fmt.Errorf(
				"jwks url of jwt provider %q must not have leading or trailing whitespace",
				name,
			)
		}
		jwksurl, err := url.Parse(provider.JWKSURL)
		if err != nil {
			return fmt.Errorf(
				"jwks url of jwt provider %q is invalid",
				name,
			)
		}
		if jwksurl.Scheme != "https" {
			return fmt.Errorf(
				"jwks url of jwt provider %q must use https scheme",
				name,
			)
		}
		if jwksurl.Hostname() == "" {
			return fmt.Errorf(
				"jwks url of jwt provider %q must have a host",
				name,
			)
		}
		if jwksurl.User != nil {
			return fmt.Errorf(
				"jwks url of jwt provider %q must not have user info",
				name,
			)
		}
		if strings.Contains(provider.JWKSURL, "#") {
			return fmt.Errorf(
				"jwks url of jwt provider %q must not have a fragment",
				name,
			)
		}
		if len(provider.Algorithms) != 1 || provider.Algorithms[0] != "RS256" {
			return fmt.Errorf(
				"algorithms of jwt provider %q must contain only RS256",
				name,
			)
		}
		if len(provider.Audiences) == 0 {
			return fmt.Errorf(
				"audiences of jwt provider %q must not be empty",
				name,
			)
		}
		seenAudiences := make(map[string]struct{}, len(provider.Audiences))
		for _, audience := range provider.Audiences {
			if _, exists := seenAudiences[audience]; exists {
				return fmt.Errorf(
					"audience %q of jwt provider %q is duplicated",
					audience,
					name,
				)
			}
			seenAudiences[audience] = struct{}{}
			if strings.TrimSpace(audience) == "" {
				return fmt.Errorf(
					"audience of jwt provider %q must not be empty",
					name,
				)
			}
			if strings.TrimSpace(audience) != audience {
				return fmt.Errorf(
					"audience %q of jwt provider %q must not have leading or trailing whitespace",
					audience,
					name,
				)
			}
		}
	}

	for _, route := range c.Routes {
		if route.Authentication == nil {
			continue
		}
		if route.Authentication.APIKey == nil && route.Authentication.JWT == nil {
			return fmt.Errorf(
				"api key and jwt of route %q is not provided",
				route.Name,
			)
		}
		if route.Authentication.APIKey != nil && route.Authentication.JWT != nil {
			return fmt.Errorf(
				"api key and jwt of route %q cannot be provided at the same time",
				route.Name,
			)
		}

		switch {
		case route.Authentication.APIKey != nil:
			apiKeyHeader := route.Authentication.APIKey.Header
			if strings.TrimSpace(apiKeyHeader) == "" {
				return fmt.Errorf(
					"api key header of route %q must not be empty",
					route.Name,
				)
			}
			if !httpguts.ValidHeaderFieldName(apiKeyHeader) {
				return fmt.Errorf(
					"api key header of route %q must be valid",
					route.Name,
				)
			}

			apiKeyCredentials := route.Authentication.APIKey.Credentials

			if len(apiKeyCredentials) == 0 {
				return fmt.Errorf(
					"api key credentials of route %q must not be empty",
					route.Name,
				)
			}

			seen := make(map[string]struct{}, len(apiKeyCredentials))
			for _, credential := range apiKeyCredentials {
				if strings.TrimSpace(credential) == "" {
					return fmt.Errorf(
						"credential of route %q must not be empty",
						route.Name,
					)
				}
				if credential != strings.TrimSpace(credential) {
					return fmt.Errorf(
						"credential %q of route %q must not have leading or trailing whitespace",
						credential,
						route.Name,
					)
				}
				if _, exists := seen[credential]; exists {
					return fmt.Errorf(
						"credential %q of route %q is duplicated",
						credential,
						route.Name,
					)
				}
				seen[credential] = struct{}{}
				if _, exists := c.APIKeys[credential]; !exists {
					return fmt.Errorf(
						"credential %q of route %q must be in api_keys config",
						credential,
						route.Name,
					)
				}
			}
		case route.Authentication.JWT != nil:
			if strings.TrimSpace(route.Authentication.JWT.Provider) == "" {
				return fmt.Errorf(
					"jwt provider of route %q must not be empty",
					route.Name,
				)
			}
			if strings.TrimSpace(route.Authentication.JWT.Provider) != route.Authentication.JWT.Provider {
				return fmt.Errorf(
					"jwt provider %q of route %q must not have leading or trailing whitespace",
					route.Authentication.JWT.Provider,
					route.Name,
				)
			}
			if _, exists := c.JWTProviders[route.Authentication.JWT.Provider]; !exists {
				return fmt.Errorf(
					"jwt provider %q of route %q must be in jwt_providers config",
					route.Authentication.JWT.Provider,
					route.Name,
				)
			}
		}

	}
	return nil
}

func resolveAPIKeys(
	definitions map[string]APIKeyCredentialConfig,
	lookupEnv func(string) (string, bool),
) (map[string]APIKeyDigest, error) {
	if len(definitions) == 0 {
		return nil, nil
	}
	apiKeyDigests := make(
		map[string]APIKeyDigest,
		len(definitions),
	)
	digestOwner := make(
		map[APIKeyDigest]string,
		len(definitions),
	)
	for credentialName, definition := range definitions {
		definitionEnvValue, ok := lookupEnv(definition.ValueEnv)
		if !ok {
			return nil, fmt.Errorf(
				"environment value of api key %q was not defined",
				credentialName,
			)
		}
		if strings.TrimSpace(definitionEnvValue) == "" {
			return nil, fmt.Errorf(
				"environment value of api key %q must not be empty",
				credentialName,
			)
		}
		if definitionEnvValue != strings.TrimSpace(definitionEnvValue) {
			return nil, fmt.Errorf(
				"environment value of api key %q must not have leading or trailing whitespace",
				credentialName,
			)
		}
		if !httpguts.ValidHeaderFieldValue(definitionEnvValue) {
			return nil, fmt.Errorf(
				"header value of api key %q must be valid",
				credentialName,
			)
		}

		digest := sha256.Sum256([]byte(definitionEnvValue))
		if existingCredential, exists := digestOwner[digest]; exists {
			return nil, fmt.Errorf(
				"API key credentials %q and %q resolve to the same secret",
				credentialName,
				existingCredential,
			)
		}
		digestOwner[digest] = credentialName
		apiKeyDigests[credentialName] = digest
	}
	return apiKeyDigests, nil
}
