package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/chyioishi/devgate/internal/config"
	"github.com/chyioishi/devgate/internal/jwtauth"
	"github.com/chyioishi/devgate/internal/router"
)

// JWKSRefresher runs periodic refreshes for a provider's existing JWKS cache.
type JWKSRefresher struct {
	cache    *jwtauth.JWKSCache
	interval time.Duration
	observer jwtauth.JWKSRefreshObserver
	logger   *slog.Logger
}

// JWKSRefreshObserver logs failed attempts to refresh a provider's keys.
type JWKSRefreshObserver struct {
	logger *slog.Logger
}

// Run refreshes keys until the gateway stops its background runners.
func (refresher *JWKSRefresher) Run(ctx context.Context) {
	if err := refresher.cache.Run(ctx, refresher.interval, refresher.observer); err != nil {
		refresher.logger.ErrorContext(
			ctx,
			"JWKS refresh runner stopped",
			"error", err,
		)
	}
}

// RecordRefresh logs a warning on failure and does nothing on success.
func (observer *JWKSRefreshObserver) RecordRefresh(err error) {
	if err != nil {
		observer.logger.Warn(
			"JWKS refresh failed",
			"error", err,
		)
	}
}

type jwtProvider struct {
	verifier *jwtauth.Verifier
	cache    *jwtauth.JWKSCache
}

func NewJWTMiddleware(
	next http.Handler,
	authPolicy router.JWTAuthenticationPolicy,
	providersByName map[string]jwtProvider,
	errorResponder jwtauth.ErrorResponder,
	observer jwtauth.Observer,
) (http.Handler, error) {
	provider, exists := providersByName[authPolicy.Provider]
	if !exists {
		return nil, fmt.Errorf("provider %q was not found", authPolicy.Provider)
	}
	return jwtauth.NewMiddleware(
		next,
		provider.verifier,
		errorResponder,
		observer,
	)
}

func newJWTProviders(
	ctx context.Context,
	client *http.Client,
	routes []router.Route,
	configs map[string]config.JWTProviderConfig,
	maxAge time.Duration,
) (map[string]jwtProvider, error) {
	providersByName := make(map[string]jwtProvider, len(routes))
	for _, route := range routes {
		if route.Authentication == nil || route.Authentication.JWT == nil {
			continue
		}
		providerName := route.Authentication.JWT.Provider
		if _, exists := providersByName[providerName]; exists {
			continue
		}
		providerConfig, exists := configs[providerName]
		if !exists {
			return nil, fmt.Errorf("config for provider %q was not found", providerName)
		}
		provider, err := newJWTProvider(
			ctx,
			client,
			&providerConfig,
			maxAge,
		)
		if err != nil {
			return nil, fmt.Errorf("create %q JWT provider: %w", providerName, err)
		}
		providersByName[providerName] = provider
	}
	return providersByName, nil
}

func newJWTProvider(
	ctx context.Context,
	client *http.Client,
	config *config.JWTProviderConfig,
	maxAge time.Duration,
) (jwtProvider, error) {
	if config == nil {
		return jwtProvider{}, errors.New("jwt provider config was not provided")
	}
	fetcher, err := jwtauth.NewJWKSFetcher(client, config.JWKSURL)
	if err != nil {
		return jwtProvider{}, fmt.Errorf("create JWT fetcher: %w", err)
	}
	cache, err := jwtauth.NewJWKSCache(fetcher, maxAge)
	if err != nil {
		return jwtProvider{}, fmt.Errorf("create JWT cache: %w", err)
	}
	verifier, err := jwtauth.NewVerifierWithKeySource(
		config.Issuer,
		config.Audiences,
		cache,
	)
	if err != nil {
		return jwtProvider{}, fmt.Errorf("create JWT verifier: %w", err)
	}
	if err := cache.Refresh(ctx); err != nil {
		return jwtProvider{}, fmt.Errorf("load initial JWKs: %w", err)
	}
	return jwtProvider{verifier: verifier, cache: cache}, nil
}
