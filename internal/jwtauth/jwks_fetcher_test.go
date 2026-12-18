package jwtauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestNewJWKSFetcherDoesNotMakeRequests(t *testing.T) {
	client := &http.Client{Transport: unexpectedJWKSTransport{t: t}}

	got, err := NewJWKSFetcher(client, "https://identity.example.com/keys%23current")
	if err != nil {
		t.Fatalf("NewJWKSFetcher() error = %v", err)
	}
	if got == nil {
		t.Fatal("NewJWKSFetcher() = nil, want a fetcher")
	}
}

func TestNewJWKSFetcherRejectsInvalidConfiguration(t *testing.T) {
	const secret = "test-password"
	tests := []struct {
		name      string
		url       string
		nilClient bool
	}{
		{name: "nil client", url: "https://identity.example.com/keys", nilClient: true},
		{name: "empty URL"},
		{name: "leading whitespace", url: " https://identity.example.com/keys"},
		{name: "trailing whitespace", url: "https://identity.example.com/keys "},
		{name: "malformed URL with password", url: "https://user:" + secret + "@identity.example.com/%zz"},
		{name: "HTTP with sensitive query", url: "http://identity.example.com/keys?secret=" + secret},
		{name: "relative URL", url: "/keys"},
		{name: "port without hostname", url: "https://:443/keys"},
		{name: "userinfo", url: "https://user:" + secret + "@identity.example.com/keys"},
		{name: "fragment", url: "https://identity.example.com/keys#current"},
		{name: "empty fragment", url: "https://identity.example.com/keys#"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &http.Client{Transport: unexpectedJWKSTransport{t: t}}
			if tt.nilClient {
				client = nil
			}
			got, err := NewJWKSFetcher(client, tt.url)
			if err == nil || got != nil {
				t.Fatal("NewJWKSFetcher() must return a nil fetcher and an error")
			}
			message := err.Error()
			if strings.Contains(message, secret) || (tt.url != "" && strings.Contains(message, tt.url)) {
				t.Fatal("NewJWKSFetcher() error exposes the configured URL or secret")
			}
		})
	}
}

func TestGetJWKSDoesNotFollowRedirects(t *testing.T) {
	type contextKey struct{}
	ctx := context.WithValue(t.Context(), contextKey{}, "jwks-test")
	const endpoint = "https://identity.example.com/keys"
	originalRedirectErr := errors.New("original redirect policy")
	calls := 0
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return originalRedirectErr },
		Transport: jwksRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			if calls > 1 {
				t.Fatal("getJWKS followed a redirect")
			}
			if req.Method != http.MethodGet || req.URL.String() != endpoint || req.Body != nil {
				t.Errorf("request = %s %s, body %v; want GET %s with no body", req.Method, req.URL, req.Body, endpoint)
			}
			if got := req.Context().Value(contextKey{}); got != "jwks-test" {
				t.Errorf("request context value = %v, want jwks-test", got)
			}
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": {"https://other.example.com/keys"}},
				Body:       http.NoBody,
			}, nil
		}),
	}
	fetcher, err := NewJWKSFetcher(client, endpoint)
	if err != nil {
		t.Fatalf("NewJWKSFetcher() error = %v", err)
	}
	response, err := fetcher.getJWKS(ctx)
	if err != nil {
		t.Fatalf("getJWKS() error = %v", err)
	}
	t.Cleanup(func() {
		if err := response.Body.Close(); err != nil {
			t.Errorf("close response body: %v", err)
		}
	})
	if response.StatusCode != http.StatusFound || calls != 1 {
		t.Errorf("getJWKS() status = %d, requests = %d; want 302 and 1", response.StatusCode, calls)
	}
	if err := client.CheckRedirect(nil, nil); !errors.Is(err, originalRedirectErr) {
		t.Errorf("original redirect policy returned %v, want %v", err, originalRedirectErr)
	}
}

func TestGetJWKSSanitizesRequestErrors(t *testing.T) {
	const secret = "test-query-secret"
	tests := []struct {
		name  string
		cause error
		want  error
	}{
		{name: "network error", cause: errors.New("network failure")},
		{name: "canceled", cause: context.Canceled, want: context.Canceled},
		{name: "deadline exceeded", cause: context.DeadlineExceeded, want: context.DeadlineExceeded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &http.Client{
				Transport: jwksRoundTripFunc(func(*http.Request) (*http.Response, error) {
					return nil, fmt.Errorf("transport detail %s: %w", secret, tt.cause)
				}),
			}
			fetcher, err := NewJWKSFetcher(client, "https://identity.example.com/keys?secret="+secret)
			if err != nil {
				t.Fatalf("NewJWKSFetcher() error = %v", err)
			}
			response, err := fetcher.getJWKS(t.Context())
			if response != nil {
				if closeErr := response.Body.Close(); closeErr != nil {
					t.Errorf("close unexpected response: %v", closeErr)
				}
				t.Error("getJWKS() returned a non-nil response")
			}
			if err == nil {
				t.Fatal("getJWKS() returned no error")
			}
			if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "identity.example.com") {
				t.Fatal("getJWKS() error exposes the endpoint or transport details")
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("getJWKS() error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestFetchJWKS(t *testing.T) {
	const kid = "remote-key-id"
	publicKey := &newTestRSAKey(t).PublicKey
	signingKey := encodeTestRSAJWK(kid, publicKey)
	encryptionKey := jwk{KeyID: "encryption", KeyType: "RSA", Use: "enc"}
	tests := []struct {
		name    string
		keys    []jwk
		raw     string
		wantErr string
	}{
		{name: "indexes only signing keys", keys: []jwk{encryptionKey, signingKey}},
		{name: "malformed document", raw: `{"keys":[`, wantErr: "parse JWKS failed"},
		{name: "empty set", keys: []jwk{}, wantErr: "no usable RS256 keys"},
		{name: "only encryption keys", keys: []jwk{encryptionKey}, wantErr: "no usable RS256 keys"},
		{name: "duplicate signing key ID", keys: []jwk{signingKey, signingKey}, wantErr: "index JWKS failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw := tt.raw
			if raw == "" {
				data, err := json.Marshal(jwkSet{Keys: tt.keys})
				if err != nil {
					t.Fatalf("marshal JWKS: %v", err)
				}
				raw = string(data)
			}
			client := &http.Client{Transport: jwksRoundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(raw))}, nil
			})}
			fetcher, err := NewJWKSFetcher(client, "https://identity.example.com/keys")
			if err != nil {
				t.Fatalf("NewJWKSFetcher() error = %v", err)
			}
			got, err := fetcher.Fetch(t.Context())
			if tt.wantErr != "" {
				if got != nil || err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Fetch() = %v, %v; want nil keys and error containing %q", got, err, tt.wantErr)
				}
				if strings.Contains(err.Error(), kid) {
					t.Fatal("Fetch() error exposes the remote key ID")
				}
				return
			}
			if err != nil || len(got) != 1 {
				t.Fatalf("Fetch() returned %d keys, error = %v; want 1 key and nil error", len(got), err)
			}
			if key := got[kid]; key == nil || !key.Equal(publicKey) {
				t.Errorf("Fetch() did not return the expected signing key for %q", kid)
			}
		})
	}
}

func TestReadJWKSBody(t *testing.T) {
	const limit = 1 << 20
	const secret = "test-body-secret"
	tests := []struct {
		name   string
		status int
		data   string
		cause  error
		want   string
	}{
		{name: "short reads", status: http.StatusOK, data: strings.Repeat("abcde", 300)},
		{name: "exact limit", status: http.StatusOK, data: strings.Repeat("a", limit)},
		{name: "oversized", status: http.StatusOK, data: strings.Repeat("a", limit+2), want: "response"},
		{name: "non-OK status", status: http.StatusFound, data: secret, want: "302"},
		{name: "partial read failure", status: http.StatusOK, data: "abc", cause: errors.New(secret), want: "response"},
		{name: "cancellation", status: http.StatusOK, cause: context.Canceled},
		{name: "deadline", status: http.StatusOK, cause: context.DeadlineExceeded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := &trackedJWKSBody{reader: strings.NewReader(tt.data), cause: tt.cause}
			client := &http.Client{Transport: jwksRoundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tt.status, Body: body, ContentLength: -1}, nil
			})}
			fetcher, err := NewJWKSFetcher(client, "https://identity.example.com/keys")
			if err != nil {
				t.Fatalf("NewJWKSFetcher() error = %v", err)
			}
			got, err := fetcher.readJWKS(t.Context())
			if body.closes != 1 {
				t.Errorf("body closed %d times, want 1", body.closes)
			}
			if tt.status != http.StatusOK && body.read != 0 {
				t.Errorf("read %d bytes from non-OK response, want 0", body.read)
			}
			if len(tt.data) > limit && body.read != limit+1 {
				t.Errorf("read %d bytes from oversized response, want %d", body.read, limit+1)
			}
			if tt.want == "" && tt.cause == nil {
				if err != nil || string(got) != tt.data {
					t.Errorf("readJWKS() = (%d bytes, %v), want %d matching bytes", len(got), err, len(tt.data))
				}
				return
			}
			if got != nil || err == nil {
				t.Fatal("readJWKS() must return a nil body and an error")
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatal("readJWKS() error exposes response or transport details")
			}
			if tt.want != "" && !strings.Contains(err.Error(), tt.want) {
				t.Errorf("readJWKS() error = %v, want %q", err, tt.want)
			}
			if tt.want == "" && !errors.Is(err, tt.cause) {
				t.Errorf("readJWKS() error = %v, want %v", err, tt.cause)
			}
		})
	}
}

type trackedJWKSBody struct {
	reader *strings.Reader
	cause  error
	read   int
	closes int
}

func (b *trackedJWKSBody) Read(p []byte) (int, error) {
	n, err := b.reader.Read(p[:min(len(p), 1024)])
	b.read += n
	if err == io.EOF && b.cause != nil {
		return n, b.cause
	}
	return n, err
}

func (b *trackedJWKSBody) Close() error {
	b.closes++
	return nil
}

type jwksRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn jwksRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

type unexpectedJWKSTransport struct {
	t *testing.T
}

func (rt unexpectedJWKSTransport) RoundTrip(*http.Request) (*http.Response, error) {
	rt.t.Fatal("JWKS fetcher constructor made an HTTP request")
	return nil, nil
}
