package main

import (
	"crypto/rand"
	"crypto/rsa"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chyioishi/devgate/internal/config"
	"github.com/chyioishi/devgate/internal/gateway"
	"github.com/chyioishi/devgate/internal/jwtauth"
	"github.com/chyioishi/devgate/internal/metrics"
	"github.com/chyioishi/devgate/internal/router"
	"github.com/golang-jwt/jwt/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestConfiguredJWTGatewayRoute(t *testing.T) {
	const providerName = "company-sso"
	const kid = "orders-key"
	cfg := testJWTProviderConfig()
	routes, err := routesFromConfig([]config.RouteConfig{{
		Name: "orders", PathPrefix: "/orders",
		Authentication: &config.AuthenticationConfig{
			JWT: &config.JWTAuthenticationConfig{Provider: providerName},
		},
		DirectResponse: &config.DirectResponseConfig{StatusCode: http.StatusNoContent},
	}})
	if err != nil {
		t.Fatalf("map routes: %v", err)
	}
	routeRouter, err := router.New(routes)
	if err != nil {
		t.Fatalf("build router: %v", err)
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}
	body := testJWKSBody(kid, &key.PublicKey)
	fetches := 0
	client := &http.Client{Transport: routeHealthRoundTripFunc(func(*http.Request) (*http.Response, error) {
		fetches++
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	providers, err := newJWTProviders(
		t.Context(), client, routes, map[string]config.JWTProviderConfig{providerName: cfg}, time.Minute,
	)
	if err != nil {
		t.Fatalf("build JWT providers: %v", err)
	}
	if fetches != 1 {
		t.Fatalf("initial JWKS requests = %d, want 1", fetches)
	}
	factory := func(
		next http.Handler, policy router.JWTAuthenticationPolicy, responder jwtauth.ErrorResponder,
		observer jwtauth.Observer,
	) (http.Handler, error) {
		return NewJWTMiddleware(next, policy, providers, responder, observer)
	}
	registry := prometheus.NewRegistry()
	runtime, err := routeRuntimeForAuthenticationTest(
		routes, newTestRateLimiterFactory(), nil, factory, metrics.NewAuthentication(registry),
	)
	if err != nil {
		t.Fatalf("build route runtime: %v", err)
	}
	handler := gateway.New(
		routeRouter, runtime.handlers, nil, discardLogger(), metrics.NewHTTP(registry),
	)
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.RegisteredClaims{
		Issuer: cfg.Issuer, Subject: "client", Audience: jwt.ClaimStrings(cfg.Audiences),
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute)),
	})
	token.Header["kid"] = kid
	raw, err := token.SignedString(key)
	if err != nil {
		t.Fatalf("sign test JWT: %v", err)
	}
	for _, tt := range []struct {
		name   string
		bearer string
		status int
	}{
		{name: "missing token", status: http.StatusUnauthorized},
		{name: "valid token", bearer: raw, status: http.StatusNoContent},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/orders", nil)
			if tt.bearer != "" {
				req.Header.Set("Authorization", "Bearer "+tt.bearer)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tt.status {
				t.Errorf("status = %d, want %d", rec.Code, tt.status)
			}
			if tt.status == http.StatusUnauthorized && rec.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Error("missing Bearer challenge")
			}
		})
	}
	if fetches != 1 {
		t.Errorf("JWKS requests = %d, want only the initial fetch", fetches)
	}
	const wantMetrics = `
# HELP devgate_authentication_requests_total Total number of HTTP requests by authentication method and outcome.
# TYPE devgate_authentication_requests_total counter
devgate_authentication_requests_total{method="jwt",outcome="authenticated",route="orders"} 1
devgate_authentication_requests_total{method="jwt",outcome="rejected",route="orders"} 1
`
	if err := testutil.GatherAndCompare(
		registry, strings.NewReader(wantMetrics), "devgate_authentication_requests_total",
	); err != nil {
		t.Fatalf("authentication metrics mismatch: %v", err)
	}
}
