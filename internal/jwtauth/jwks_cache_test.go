package jwtauth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestNewJWKSCacheRejectsNilFetcher(t *testing.T) {
	got, err := NewJWKSCache(nil, time.Minute)
	if got != nil || err == nil {
		t.Fatalf("NewJWKSCache(nil) = %v, %v; want nil cache and an error", got, err)
	}
}

func TestNewJWKSCacheRejectsNonPositiveMaxAge(t *testing.T) {
	fetcher, err := NewJWKSFetcher(&http.Client{}, "https://identity.example.com/keys")
	if err != nil {
		t.Fatalf("NewJWKSFetcher() error = %v", err)
	}
	for _, maxAge := range []time.Duration{0, -time.Second} {
		if got, err := NewJWKSCache(fetcher, maxAge); got != nil || err == nil {
			t.Errorf("NewJWKSCache(fetcher, %s) = %v, %v; want nil cache and an error", maxAge, got, err)
		}
	}
}

func TestJWKSCacheRunRejectsInvalidInterval(t *testing.T) {
	const maxAge = time.Minute
	fetcher, err := NewJWKSFetcher(
		&http.Client{Transport: unexpectedJWKSTransport{t: t}},
		"https://identity.example.com/keys",
	)
	if err != nil {
		t.Fatalf("NewJWKSFetcher() error = %v", err)
	}
	cache, err := NewJWKSCache(fetcher, maxAge)
	if err != nil {
		t.Fatalf("NewJWKSCache() error = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, interval := range []time.Duration{-time.Second, 0, maxAge, maxAge + time.Second} {
		if err := cache.Run(ctx, interval, nil); err == nil {
			t.Errorf("Run() with interval %s returned no error", interval)
		}
	}
}

func TestJWKSCacheRunRefreshesUntilCanceled(t *testing.T) {
	const interval = time.Second
	const kid = "signing-key"
	want := &newTestRSAKey(t).PublicKey
	data, err := json.Marshal(jwkSet{Keys: []jwk{encodeTestRSAJWK(kid, want)}})
	if err != nil {
		t.Fatalf("marshal JWKS: %v", err)
	}

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var requests atomic.Int32
		client := &http.Client{Transport: jwksRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch requests.Add(1) {
			case 1:
				return nil, context.DeadlineExceeded
			case 2:
				body := io.NopCloser(strings.NewReader(string(data)))
				return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
			default:
				// A timeout keeps the test bounded if Run passes the wrong context.
				select {
				case <-req.Context().Done():
					return nil, req.Context().Err()
				case <-time.After(5 * interval):
					return nil, context.DeadlineExceeded
				}
			}
		})}
		fetcher, err := NewJWKSFetcher(client, "https://identity.example.com/keys")
		if err != nil {
			t.Fatalf("NewJWKSFetcher() error = %v", err)
		}
		cache, err := NewJWKSCache(fetcher, time.Minute)
		if err != nil {
			t.Fatalf("NewJWKSCache() error = %v", err)
		}
		done := make(chan error, 1)
		results := make(chan error, 4)
		observer := jwksRefreshObserverFunc(func(err error) {
			if err == nil {
				// Lookup also verifies that successful refreshes are reported outside the cache lock.
				if key, ok := cache.Lookup(kid); !ok || key == nil || !key.Equal(want) {
					t.Error("observer ran before the refreshed key was available")
				}
			}
			results <- err
		})
		go func() { done <- cache.Run(ctx, interval, observer) }()
		synctest.Wait()
		if got := requests.Load(); got != 0 {
			t.Fatalf("got %d requests before the first tick, want 0", got)
		}
		<-time.After(interval)
		synctest.Wait()
		if got := requests.Load(); got != 1 {
			t.Fatalf("got %d requests after the first tick, want 1", got)
		}
		select {
		case err := <-results:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("first refresh result = %v, want a request timeout", err)
			}
		default:
			t.Fatal("observer did not report the request timeout")
		}
		<-time.After(interval)
		synctest.Wait()
		if key, ok := cache.Lookup(kid); requests.Load() != 2 || !ok || key == nil || !key.Equal(want) {
			t.Fatalf("second tick did not load the key after the first tick failed; requests = %d", requests.Load())
		}
		select {
		case err := <-results:
			if err != nil {
				t.Errorf("second refresh result = %v, want nil", err)
			}
		default:
			t.Fatal("observer did not report the successful refresh")
		}
		<-time.After(2 * interval)
		synctest.Wait()
		if got := requests.Load(); got != 3 {
			t.Fatalf("got %d requests with a refresh in flight, want 3", got)
		}
		cancel()
		synctest.Wait()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run() error after cancellation = %v, want nil", err)
			}
		default:
			t.Fatal("Run did not stop after canceling an in-flight refresh")
		}
		select {
		case err := <-results:
			t.Errorf("unexpected refresh result after cancellation: %v", err)
		default:
		}
	})
}

type jwksRefreshObserverFunc func(error)

func (fn jwksRefreshObserverFunc) RecordRefresh(err error) {
	fn(err)
}

func TestJWKSCacheExpiresAtMaxAge(t *testing.T) {
	const kid = "signing-key"
	const maxAge = time.Minute
	want := &newTestRSAKey(t).PublicKey
	data, err := json.Marshal(jwkSet{Keys: []jwk{encodeTestRSAJWK(kid, want)}})
	if err != nil {
		t.Fatalf("marshal JWKS: %v", err)
	}

	synctest.Test(t, func(t *testing.T) {
		status := http.StatusOK
		requests := 0
		client := &http.Client{Transport: jwksRoundTripFunc(func(*http.Request) (*http.Response, error) {
			requests++
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
		})}
		fetcher, err := NewJWKSFetcher(client, "https://identity.example.com/keys")
		if err != nil {
			t.Fatalf("NewJWKSFetcher() error = %v", err)
		}
		cache, err := NewJWKSCache(fetcher, maxAge)
		if err != nil {
			t.Fatalf("NewJWKSCache() error = %v", err)
		}
		if err := cache.Refresh(t.Context()); err != nil {
			t.Fatalf("initial Refresh() error = %v", err)
		}

		<-time.After(maxAge - time.Nanosecond)
		status = http.StatusServiceUnavailable
		if err := cache.Refresh(t.Context()); err == nil {
			t.Fatal("failed Refresh() returned no error")
		}
		if key, ok := cache.Lookup(kid); !ok || key == nil || !key.Equal(want) {
			t.Fatal("Lookup missed one nanosecond before expiration")
		}
		<-time.After(time.Nanosecond)
		if key, ok := cache.Lookup(kid); key != nil || ok {
			t.Fatal("Lookup returned an expired key at the exact age limit")
		}

		status = http.StatusOK
		if err := cache.Refresh(t.Context()); err != nil {
			t.Fatalf("recovery Refresh() error = %v", err)
		}
		if key, ok := cache.Lookup(kid); !ok || key == nil || !key.Equal(want) {
			t.Fatal("Lookup missed after a successful refresh")
		}
		if requests != 3 {
			t.Errorf("got %d HTTP requests, want exactly three refresh requests", requests)
		}
	})
}

func TestJWKSCacheRefresh(t *testing.T) {
	first := &newTestRSAKey(t).PublicKey
	second := &newTestRSAKey(t).PublicKey
	tests := []struct {
		name    string
		status  int
		keys    []jwk
		wantKID string
		wantErr bool
	}{
		{name: "first load", status: http.StatusOK, keys: []jwk{encodeTestRSAJWK("first", first)}, wantKID: "first"},
		{
			name:    "rotate",
			status:  http.StatusOK,
			keys:    []jwk{encodeTestRSAJWK("second", second)},
			wantKID: "second",
		},
		{name: "fetch failure", status: http.StatusServiceUnavailable, wantKID: "second", wantErr: true},
	}
	requests := 0
	client := &http.Client{Transport: jwksRoundTripFunc(func(*http.Request) (*http.Response, error) {
		if requests >= len(tests) {
			t.Fatal("unexpected extra JWKS request")
		}
		step := tests[requests]
		requests++
		data, err := json.Marshal(jwkSet{Keys: step.keys})
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: step.status, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	})}
	fetcher, err := NewJWKSFetcher(client, "https://identity.example.com/keys")
	if err != nil {
		t.Fatalf("NewJWKSFetcher() error = %v", err)
	}
	cache, err := NewJWKSCache(fetcher, time.Minute)
	if err != nil {
		t.Fatalf("NewJWKSCache() error = %v", err)
	}
	if key, ok := cache.Lookup("first"); key != nil || ok || requests != 0 {
		t.Fatal("new cache should be empty and should not fetch keys")
	}
	for i, step := range tests {
		err := cache.Refresh(t.Context())
		if (err != nil) != step.wantErr {
			t.Fatalf("%s: Refresh() error = %v, want error: %t", step.name, err, step.wantErr)
		}
		if requests != i+1 {
			t.Fatalf("%s: got %d HTTP requests, want %d", step.name, requests, i+1)
		}
		want := first
		if step.wantKID == "second" {
			want = second
		}
		got, ok := cache.Lookup(step.wantKID)
		if !ok || got == nil || !got.Equal(want) {
			t.Fatalf("%s: expected key %q with matching public key material", step.name, step.wantKID)
		}
		other := "second"
		if step.wantKID == "second" {
			other = "first"
		}
		if key, ok := cache.Lookup(other); key != nil || ok {
			t.Errorf("%s: Lookup(%q) found a key that should be absent", step.name, other)
		}
		if requests != i+1 {
			t.Fatalf("%s: Lookup made an HTTP request", step.name)
		}
	}
}

func TestJWKSCacheLookupReturnsIndependentKey(t *testing.T) {
	const kid = "signing-key"
	want := &newTestRSAKey(t).PublicKey
	data, err := json.Marshal(jwkSet{Keys: []jwk{encodeTestRSAJWK(kid, want)}})
	if err != nil {
		t.Fatalf("marshal JWKS: %v", err)
	}
	requests := 0
	client := &http.Client{Transport: jwksRoundTripFunc(func(*http.Request) (*http.Response, error) {
		requests++
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	})}
	fetcher, err := NewJWKSFetcher(client, "https://identity.example.com/keys")
	if err != nil {
		t.Fatalf("NewJWKSFetcher() error = %v", err)
	}
	cache, err := NewJWKSCache(fetcher, time.Minute)
	if err != nil {
		t.Fatalf("NewJWKSCache() error = %v", err)
	}
	if err := cache.Refresh(t.Context()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}

	first, ok := cache.Lookup(kid)
	if !ok || first == nil || !first.Equal(want) {
		t.Fatal("first Lookup did not return the expected key")
	}
	first.N.SetInt64(1)
	first.E = 3
	second, ok := cache.Lookup(kid)
	if !ok || second == nil || !second.Equal(want) {
		t.Fatal("mutating a Lookup result changed the cached key")
	}
	if key, ok := cache.Lookup("unknown"); key != nil || ok {
		t.Fatal("Lookup returned a key for an unknown ID")
	}
	if requests != 1 {
		t.Errorf("got %d HTTP requests, want only the refresh request", requests)
	}
}
