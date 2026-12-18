package jwtauth

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"time"
)

// JWKSCache stores the last successfully fetched set of signing keys.
type JWKSCache struct {
	mu          sync.RWMutex
	fetcher     *JWKSFetcher
	maxAge      time.Duration
	lastRefresh time.Time
	jwksKeys    map[string]*rsa.PublicKey
}

// JWKSRefreshObserver records the result of a background JWKS refresh.
// A nil error indicates success. Implementations should return promptly.
type JWKSRefreshObserver interface {
	RecordRefresh(err error)
}

// NewJWKSCache creates an empty cache without fetching keys.
func NewJWKSCache(fetcher *JWKSFetcher, maxAge time.Duration) (*JWKSCache, error) {
	if fetcher == nil {
		return nil, errors.New("fetcher was not provided")
	}
	if maxAge <= 0 {
		return nil, errors.New("max age must be positive")
	}
	return &JWKSCache{
		fetcher: fetcher,
		maxAge:  maxAge,
	}, nil
}

// Run refreshes the cache on each tick until ctx is canceled.
// It waits for the first tick and retries failed refreshes on subsequent ticks.
// The observer may be nil. Run does not report refreshes interrupted by shutdown.
// Do not call Refresh or start another Run while Run is active.
func (c *JWKSCache) Run(
	ctx context.Context,
	interval time.Duration,
	observer JWKSRefreshObserver,
) error {
	if interval <= 0 {
		return errors.New("interval must be positive")
	}
	if interval >= c.maxAge {
		return fmt.Errorf("refresh interval must be less than %v", c.maxAge)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			err := c.Refresh(ctx)
			if ctx.Err() != nil {
				return nil
			} else if observer != nil {
				observer.RecordRefresh(err)
			}
		case <-ctx.Done():
			return nil
		}
	}
}

// Lookup returns a copy of the cached key for kid without making a network request.
// It reports a miss if the key is absent or the key set has reached its maximum age.
func (c *JWKSCache) Lookup(kid string) (*rsa.PublicKey, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	now := time.Now()
	if now.Sub(c.lastRefresh) >= c.maxAge {
		return nil, false
	}
	if key, exists := c.jwksKeys[kid]; exists {
		return &rsa.PublicKey{
			N: new(big.Int).Set(key.N),
			E: key.E,
		}, true
	}
	return nil, false
}

// Refresh replaces the key set and its freshness timestamp on success.
// On error it preserves both.
// Callers must not run concurrent refreshes on the same cache.
func (c *JWKSCache) Refresh(ctx context.Context) error {
	jwksKeys, err := c.fetcher.Fetch(ctx)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.jwksKeys = jwksKeys
	c.lastRefresh = time.Now()
	return nil
}
