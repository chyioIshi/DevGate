package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/chyioishi/devgate/internal/config"
	"github.com/chyioishi/devgate/internal/jwtauth"
	"github.com/chyioishi/devgate/internal/router"
	"github.com/golang-jwt/jwt/v5"
)

func TestNewJWTProviderLoadsInitialKeys(t *testing.T) {
	cfg := testJWTProviderConfig()
	const kid = "signing-key"
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}
	body := testJWKSBody(kid, &key.PublicKey)
	requests := 0
	client := &http.Client{Transport: routeHealthRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests++
		if req.URL.String() != cfg.JWKSURL {
			t.Error("initial request used the wrong JWKS URL")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}

	provider, err := newJWTProvider(t.Context(), client, &cfg, time.Minute)
	if err != nil || provider.verifier == nil || provider.cache == nil {
		t.Fatalf("newJWTProvider() must return a verifier and cache, error = %v", err)
	}
	if got, ok := provider.cache.Lookup(kid); !ok || got == nil || !got.Equal(&key.PublicKey) {
		t.Fatal("cache does not contain the initial signing key")
	}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.RegisteredClaims{
		Issuer: cfg.Issuer, Audience: jwt.ClaimStrings(cfg.Audiences), Subject: "client",
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute)),
	})
	token.Header["kid"] = kid
	raw, err := token.SignedString(key)
	if err != nil {
		t.Fatalf("sign test JWT: %v", err)
	}
	if got, err := provider.verifier.Verify(raw); err != nil || got.Issuer != cfg.Issuer || got.Subject != "client" {
		t.Fatalf("Verify() did not authenticate the expected identity: %v", err)
	}
	if requests != 1 {
		t.Errorf("requests = %d, want one initial fetch and no fetch during verification", requests)
	}
}

func TestNewJWTProviderRejectsFailedInitialLoad(t *testing.T) {
	for _, tt := range []struct {
		name  string
		cause error
	}{
		{name: "unavailable endpoint"},
		{name: "canceled", cause: context.Canceled},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := testJWTProviderConfig()
			client := &http.Client{Transport: routeHealthRoundTripFunc(func(*http.Request) (*http.Response, error) {
				if tt.cause != nil {
					return nil, tt.cause
				}
				return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody}, nil
			})}
			provider, err := newJWTProvider(t.Context(), client, &cfg, time.Minute)
			if err == nil || provider.verifier != nil || provider.cache != nil {
				t.Fatal("newJWTProvider() must return no verifier or cache on failure")
			}
			if !strings.Contains(err.Error(), "load initial") || strings.Contains(err.Error(), cfg.JWKSURL) {
				t.Error("initial-load error must identify the operation without exposing the URL")
			}
			if tt.cause != nil && !errors.Is(err, tt.cause) {
				t.Errorf("newJWTProvider() error = %v, want %v", err, tt.cause)
			}
			if tt.cause == nil && !strings.Contains(err.Error(), "503") {
				t.Errorf("newJWTProvider() error = %v, want status 503", err)
			}
		})
	}
}

func TestNewJWTProviders(t *testing.T) {
	const used = "company-sso"
	const unused = "unused-sso"
	const missing = "missing-sso"
	cfg := testJWTProviderConfig()
	unusedCfg := cfg
	unusedCfg.JWKSURL = "https://unused.example.com/keys"
	configs := map[string]config.JWTProviderConfig{used: cfg, unused: unusedCfg}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}
	body := testJWKSBody("signing-key", &key.PublicKey)
	jwtRoute := func(name, provider string) router.Route {
		return router.Route{
			Name: name,
			Authentication: &router.AuthenticationPolicy{
				JWT: &router.JWTAuthenticationPolicy{Provider: provider},
			},
		}
	}
	public := router.Route{Name: "public"}
	apiKey := router.Route{
		Name: "api-key",
		Authentication: &router.AuthenticationPolicy{
			APIKey: &router.APIKeyAuthenticationPolicy{Header: "X-API-Key", Credentials: []string{"client"}},
		},
	}
	for _, tt := range []struct {
		name     string
		routes   []router.Route
		status   int
		requests int
		wantErr  []string
	}{
		{name: "no JWT routes", routes: []router.Route{public, apiKey}},
		{
			name:     "shared provider",
			routes:   []router.Route{public, jwtRoute("orders", used), apiKey, jwtRoute("billing", used)},
			status:   http.StatusOK,
			requests: 1,
		},
		{
			name:     "missing config after successful load",
			routes:   []router.Route{jwtRoute("orders", used), jwtRoute("billing", missing)},
			status:   http.StatusOK,
			requests: 1,
			wantErr:  []string{missing, "not found"},
		},
		{
			name:     "failed initial load",
			routes:   []router.Route{jwtRoute("orders", used)},
			status:   http.StatusServiceUnavailable,
			requests: 1,
			wantErr:  []string{used, "503"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			requests := 0
			client := &http.Client{Transport: routeHealthRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests++
				if req.URL.String() != cfg.JWKSURL {
					t.Error("requested JWKS for a provider not used by any route")
				}
				return &http.Response{StatusCode: tt.status, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			got, err := newJWTProviders(t.Context(), client, tt.routes, configs, time.Minute)
			if requests != tt.requests {
				t.Errorf("JWKS requests = %d, want %d", requests, tt.requests)
			}
			if len(tt.wantErr) != 0 {
				if got != nil || err == nil {
					t.Fatal("newJWTProviders() must return a nil map and an error")
				}
				for _, part := range tt.wantErr {
					if !strings.Contains(err.Error(), part) {
						t.Errorf("error = %q, want it to contain %q", err, part)
					}
				}
				return
			}
			if err != nil || got == nil || len(got) != tt.requests {
				t.Fatalf("newJWTProviders() returned %d providers and error %v, want %d", len(got), err, tt.requests)
			}
			if tt.requests == 1 && (got[used].verifier == nil || got[used].cache == nil) {
				t.Error("map does not contain an initialized provider under its configured name")
			}
		})
	}
}

func TestNewJWTMiddlewareRejectsUnknownProvider(t *testing.T) {
	policy := router.JWTAuthenticationPolicy{Provider: "missing-sso"}
	handler, err := NewJWTMiddleware(http.NotFoundHandler(), policy, nil, nil, nil)
	if handler != nil || err == nil || !strings.Contains(err.Error(), policy.Provider) {
		t.Fatalf("NewJWTMiddleware() = %v, %v; want nil handler and an error naming the provider", handler, err)
	}
}

func TestNewJWTMiddlewareUsesNamedProvider(t *testing.T) {
	cfg := testJWTProviderConfig()
	const kid = "signing-key"
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}
	requests := 0
	client := &http.Client{Transport: routeHealthRoundTripFunc(func(*http.Request) (*http.Response, error) {
		requests++
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(testJWKSBody(kid, &key.PublicKey))),
		}, nil
	})}
	provider, err := newJWTProvider(t.Context(), client, &cfg, time.Minute)
	if err != nil {
		t.Fatalf("newJWTProvider() error = %v", err)
	}

	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	responderCalls := 0
	policy := router.JWTAuthenticationPolicy{Provider: "company-sso"}
	handler, err := NewJWTMiddleware(next, policy, map[string]jwtProvider{
		"other-sso":     {},
		policy.Provider: provider,
	}, func(w http.ResponseWriter, _ *http.Request, status int) {
		responderCalls++
		w.WriteHeader(status)
	}, nil)
	if err != nil {
		t.Fatalf("NewJWTMiddleware() error = %v", err)
	}

	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.RegisteredClaims{
		Issuer: cfg.Issuer, Audience: jwt.ClaimStrings(cfg.Audiences), Subject: "client",
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute)),
	})
	token.Header["kid"] = kid
	raw, err := token.SignedString(key)
	if err != nil {
		t.Fatalf("sign test JWT: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer "+raw)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent || responderCalls != 0 {
		t.Errorf("authenticated request: status = %d, error responder calls = %d", rec.Code, responderCalls)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusUnauthorized || responderCalls != 1 {
		t.Errorf("unauthenticated request: status = %d, error responder calls = %d", rec.Code, responderCalls)
	}
	if requests != 1 {
		t.Errorf("JWKS requests = %d, want only the initial fetch", requests)
	}
}

func TestJWKSRefresherLogsRunError(t *testing.T) {
	cfg := testJWTProviderConfig()
	fetcher, err := jwtauth.NewJWKSFetcher(&http.Client{}, cfg.JWKSURL)
	if err != nil {
		t.Fatalf("NewJWKSFetcher() error = %v", err)
	}
	cache, err := jwtauth.NewJWKSCache(fetcher, time.Minute)
	if err != nil {
		t.Fatalf("NewJWKSCache() error = %v", err)
	}
	var logs bytes.Buffer
	refresher := &JWKSRefresher{
		cache:    cache,
		interval: time.Minute,
		logger:   slog.New(slog.NewTextHandler(&logs, nil)).With("provider", "company-sso"),
	}
	refresher.Run(t.Context())
	for _, field := range []string{
		"level=ERROR",
		`msg="JWKS refresh runner stopped"`,
		"provider=company-sso",
		`error="refresh interval must be less than 1m0s"`,
	} {
		if !strings.Contains(logs.String(), field) {
			t.Errorf("log = %q, want it to contain %q", logs.String(), field)
		}
	}
}

func TestJWKSRefresherUpdatesProviderCache(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}
	oldBody := testJWKSBody("old", &key.PublicKey)
	newBody := testJWKSBody("new", &key.PublicKey)
	const interval = 20 * time.Second

	synctest.Test(t, func(t *testing.T) {
		var requests atomic.Int32
		client := &http.Client{Transport: routeHealthRoundTripFunc(func(*http.Request) (*http.Response, error) {
			body := newBody
			switch requests.Add(1) {
			case 1:
				body = oldBody
			case 2:
				return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		cfg := testJWTProviderConfig()
		provider, err := newJWTProvider(t.Context(), client, &cfg, time.Minute)
		if err != nil {
			t.Fatalf("newJWTProvider() error = %v", err)
		}
		var logs bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logs, nil)).With("provider", "company-sso")
		runtime := routeRuntime{backgroundRunners: []backgroundRunner{
			&JWKSRefresher{
				cache:    provider.cache,
				interval: interval,
				observer: &JWKSRefreshObserver{logger: logger},
				logger:   logger,
			},
		}}
		stop := runtime.startBackgroundRunners(t.Context())
		defer stop()
		synctest.Wait()
		<-time.After(interval)
		synctest.Wait()
		if _, ok := provider.cache.Lookup("old"); !ok {
			t.Error("failed refresh discarded the previous key")
		}
		<-time.After(interval)
		synctest.Wait()
		if _, ok := provider.cache.Lookup("new"); !ok {
			t.Error("provider cache did not receive the refreshed key")
		}
		if _, ok := provider.cache.Lookup("old"); ok {
			t.Error("provider cache retained the removed key")
		}
		if got := requests.Load(); got != 3 {
			t.Errorf("JWKS requests = %d, want one initial load and two refresh attempts", got)
		}
		stop()
		<-time.After(2 * interval)
		if got := requests.Load(); got != 3 {
			t.Errorf("JWKS requests after shutdown = %d, want 3", got)
		}
		lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
		if len(lines) != 1 || !strings.Contains(lines[0], "level=WARN") ||
			!strings.Contains(lines[0], "provider=company-sso") || !strings.Contains(lines[0], "503") {
			t.Errorf("logs = %q, want a single provider warning about the HTTP 503", logs.String())
		}
	})
}

func testJWKSBody(kid string, key *rsa.PublicKey) string {
	encode := base64.RawURLEncoding.EncodeToString
	return fmt.Sprintf(`{"keys":[{"kty":"RSA","kid":%q,"n":%q,"e":%q}]}`,
		kid, encode(key.N.Bytes()), encode(big.NewInt(int64(key.E)).Bytes()))
}

func testJWTProviderConfig() config.JWTProviderConfig {
	return config.JWTProviderConfig{
		Issuer:     "https://identity.example.com/",
		Audiences:  []string{"devgate-api"},
		JWKSURL:    "https://identity.example.com/keys",
		Algorithms: []string{"RS256"},
	}
}
