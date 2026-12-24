package jwtauth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chyioishi/devgate/internal/identity"
	"github.com/golang-jwt/jwt/v5"
)

func TestBearerToken(t *testing.T) {
	tests := []struct {
		name   string
		values []string
		want   string
	}{
		{name: "valid", values: []string{"Bearer aBc.DeF.XyZ"}, want: "aBc.DeF.XyZ"},
		{name: "mixed case scheme", values: []string{"bEaReR abc"}, want: "abc"},
		{name: "multiple separators", values: []string{"Bearer   abc"}, want: "abc"},
		{name: "missing header"},
		{name: "repeated header", values: []string{"Bearer abc", "Bearer abc"}},
		{name: "empty header", values: []string{""}},
		{name: "scheme only", values: []string{"Bearer"}},
		{name: "empty token", values: []string{"Bearer   "}},
		{name: "wrong scheme", values: []string{"Basic abc"}},
		{name: "tab separator", values: []string{"Bearer\tabc"}},
		{name: "tab after a space", values: []string{"Bearer \tabc"}},
		{name: "tab inside token", values: []string{"Bearer ab\tc"}},
		{name: "unicode whitespace in token", values: []string{"Bearer ab\u00a0c"}},
		{name: "trailing space", values: []string{"Bearer abc "}},
		{name: "extra part", values: []string{"Bearer abc def"}},
		{name: "comma inside token", values: []string{"Bearer abc,def"}},
		{name: "combined header values", values: []string{"Bearer abc, Bearer def"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header := make(http.Header)
			for _, value := range tt.values {
				header.Add("Authorization", value)
			}
			got, ok := bearerToken(header)
			wantOK := tt.want != ""
			if got != tt.want || ok != wantOK {
				t.Errorf("bearerToken() = (%q, %t), want (%q, %t)", got, ok, tt.want, wantOK)
			}
		})
	}
}

func TestNewMiddlewareRejectsMissingDependencies(t *testing.T) {
	for _, tt := range []struct {
		name     string
		next     http.Handler
		verifier *Verifier
	}{
		{name: "missing handler", verifier: &Verifier{}},
		{name: "missing verifier", next: http.NotFoundHandler()},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := NewMiddleware(tt.next, tt.verifier, nil, nil); got != nil || err == nil {
				t.Fatal("NewMiddleware() must return a nil handler and an error")
			}
		})
	}
}

func TestJWTMiddleware(t *testing.T) {
	type parentKey struct{}
	const parentValue = "preserved"
	const issuer = "https://issuer.example.com"
	const audience = "orders-api"
	const subject = "user-42"
	const invalidToken = "invalid-test-token"
	key := newTestRSAKey(t)
	verifier, err := NewVerifier(&key.PublicKey, issuer, []string{audience})
	if err != nil {
		t.Fatalf("NewVerifier() error = %v", err)
	}
	validToken := signTestToken(t, jwt.SigningMethodRS256, jwt.RegisteredClaims{
		Issuer:    issuer,
		Subject:   subject,
		Audience:  jwt.ClaimStrings{audience},
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
	}, key)

	for _, tt := range []struct {
		name          string
		authorization string
		customError   bool
		noObserver    bool
		wantStatus    int
	}{
		{name: "valid token", authorization: "Bearer " + validToken, wantStatus: http.StatusNoContent},
		{name: "valid token without observer", authorization: "Bearer " + validToken,
			noObserver: true, wantStatus: http.StatusNoContent},
		{name: "valid token followed by rate limit", authorization: "Bearer " + validToken,
			wantStatus: http.StatusTooManyRequests},
		{name: "missing header", wantStatus: http.StatusUnauthorized},
		{name: "wrong scheme", authorization: "Basic test", wantStatus: http.StatusUnauthorized},
		{name: "invalid token", authorization: "Bearer " + invalidToken, wantStatus: http.StatusUnauthorized},
		{name: "custom responder", customError: true, wantStatus: http.StatusUnauthorized},
	} {
		t.Run(tt.name, func(t *testing.T) {
			nextCalls, responderCalls := 0, 0
			counts := &jwtOutcomeCounts{}
			var observer Observer
			if !tt.noObserver {
				observer = counts
			}
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				nextCalls++
				if observer != nil && *counts != (jwtOutcomeCounts{authenticated: 1}) {
					t.Errorf("outcomes before next = %+v, want one authenticated request", *counts)
				}
				want := identity.Identity{Issuer: issuer, Subject: subject, Method: identity.MethodJWT}
				if got, ok := identity.FromContext(r.Context()); !ok || got != want {
					t.Errorf("identity = (%+v, %t), want (%+v, true)", got, ok, want)
				}
				if got := r.Context().Value(parentKey{}); got != parentValue {
					t.Errorf("parent context value = %v, want %q", got, parentValue)
				}
				if len(r.Header.Values("Authorization")) != 0 {
					t.Error("next received the Authorization header")
				}
				w.WriteHeader(tt.wantStatus)
			})
			var responder ErrorResponder
			if tt.customError {
				responder = func(w http.ResponseWriter, r *http.Request, status int) {
					responderCalls++
					if _, ok := identity.FromContext(r.Context()); ok {
						t.Error("rejected request received an authenticated identity")
					}
					if got := w.Header().Get("WWW-Authenticate"); got != "Bearer" {
						t.Errorf("challenge before custom response = %q, want Bearer", got)
					}
					w.WriteHeader(status)
				}
			}
			handler, err := NewMiddleware(next, verifier, responder, observer)
			if err != nil {
				t.Fatalf("NewMiddleware() error = %v", err)
			}
			ctx := context.WithValue(t.Context(), parentKey{}, parentValue)
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/orders", nil)
			if tt.authorization != "" {
				req.Header.Set("Authorization", tt.authorization)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			wantCounts := jwtOutcomeCounts{}
			if !tt.noObserver {
				if tt.wantStatus == http.StatusUnauthorized {
					wantCounts.rejected = 1
				} else {
					wantCounts.authenticated = 1
				}
			}
			if *counts != wantCounts {
				t.Errorf("outcomes = %+v, want %+v", *counts, wantCounts)
			}
			if tt.wantStatus != http.StatusUnauthorized {
				if nextCalls != 1 {
					t.Errorf("next calls = %d, want 1", nextCalls)
				}
				return
			}
			if nextCalls != 0 {
				t.Errorf("next calls = %d, want 0 on rejection", nextCalls)
			}
			if got := rec.Header().Get("WWW-Authenticate"); got != "Bearer" {
				t.Errorf("WWW-Authenticate = %q, want Bearer", got)
			}
			if tt.customError && responderCalls != 1 {
				t.Errorf("custom responder calls = %d, want 1", responderCalls)
			}
			if !tt.customError && strings.TrimSpace(rec.Body.String()) != http.StatusText(http.StatusUnauthorized) {
				t.Error("default response did not return the generic unauthorized message")
			}
		})
	}
}

type jwtOutcomeCounts struct {
	authenticated int
	rejected      int
}

func (c *jwtOutcomeCounts) RecordAuthenticatedRequest() { c.authenticated++ }
func (c *jwtOutcomeCounts) RecordRejectedRequest()      { c.rejected++ }
