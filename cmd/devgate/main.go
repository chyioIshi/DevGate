package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/chyioishi/devgate/internal/apikey"
	"github.com/chyioishi/devgate/internal/config"
	"github.com/chyioishi/devgate/internal/discovery"
	"github.com/chyioishi/devgate/internal/gateway"
	"github.com/chyioishi/devgate/internal/jwtauth"
	"github.com/chyioishi/devgate/internal/metrics"
	"github.com/chyioishi/devgate/internal/proxy"
	"github.com/chyioishi/devgate/internal/ratelimit"
	"github.com/chyioishi/devgate/internal/requestid"
	"github.com/chyioishi/devgate/internal/router"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
)

func main() {
	ctx := context.Background()
	cfg, err := config.Load()
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}
	logger, err := newLogger(os.Stdout, cfg.LogFormat, cfg.LogLevel)
	if err != nil {
		slog.Error("failed to create logger", "error", err)
		os.Exit(1)
	}
	if err := run(ctx, cfg, logger); err != nil {
		logger.Error("server stopped with an error", "error", err)
		os.Exit(1)
	}

	logger.Info("server stopped")
}

func run(ctx context.Context, cfg config.Config, logger *slog.Logger) (runErr error) {
	tlsConfig, err := loadServerTLSConfig(cfg.TLSCertFile, cfg.TLSKeyFile)
	if err != nil {
		return fmt.Errorf("configure server TLS: %w", err)
	}
	routes, err := routesFromConfig(cfg.Routes)
	if err != nil {
		return fmt.Errorf("load routes from config: %w", err)
	}
	globalErrorResponder, err := globalErrorResponderFromConfig(cfg.ErrorResponses)
	if err != nil {
		return fmt.Errorf("load global error responses: %w", err)
	}
	routeRouter, err := router.New(routes)
	if err != nil {
		return fmt.Errorf("build routing table: %w", err)
	}

	var redisClient *redis.Client
	if routesRequireRedis(routes) {
		redisClient, err = newRedisClient(ctx, cfg.Redis)
		if err != nil {
			return fmt.Errorf("create Redis client: %w", err)
		}
		defer func() {
			if err := redisClient.Close(); err != nil {
				runErr = errors.Join(
					runErr,
					fmt.Errorf("close Redis client: %w", err),
				)
			}
		}()
	}
	limiterFactory := func(
		routeName string,
		policy router.RateLimitPolicy,
	) (ratelimit.Limiter, error) {
		return newRateLimiter(
			routeName,
			policy,
			redisClient,
			cfg.Redis.KeyPrefix,
		)
	}
	apiKeyFactory := func(
		next http.Handler,
		policy router.APIKeyAuthenticationPolicy,
		responder apikey.ErrorResponder,
		observer apikey.Observer,
	) (http.Handler, error) {
		return newAPIKeyMiddleware(
			next,
			policy,
			cfg.APIKeys,
			responder,
			observer,
		)
	}

	jwtClient := &http.Client{
		Transport: &http.Transport{},
		Timeout:   10 * time.Second,
	}
	defer jwtClient.CloseIdleConnections()

	providersByName, err := newJWTProviders(
		ctx,
		jwtClient,
		routes,
		cfg.JWTProviders,
		time.Minute,
	)
	if err != nil {
		return fmt.Errorf("create JWT providers: %w", err)
	}
	jwtFactory := func(
		next http.Handler,
		policy router.JWTAuthenticationPolicy,
		responder jwtauth.ErrorResponder,
		observer jwtauth.Observer,
	) (http.Handler, error) {
		return NewJWTMiddleware(
			next,
			policy,
			providersByName,
			responder,
			observer,
		)
	}

	dnsResolver, err := discovery.NewDNSResolver(net.DefaultResolver)
	if err != nil {
		return fmt.Errorf("create DNS resolver: %w", err)
	}

	upstreamTransport, err := proxy.NewTransport(
		proxy.TransportConfig{
			MaxIdleConns:          cfg.UpstreamMaxIdleConns,
			MaxIdleConnsPerHost:   cfg.UpstreamMaxIdleConnsPerHost,
			MaxConnsPerHost:       cfg.UpstreamMaxConnsPerHost,
			IdleConnTimeout:       cfg.UpstreamIdleConnTimeout,
			ResponseHeaderTimeout: cfg.UpstreamResponseHeaderTimeout,
		},
	)
	if err != nil {
		return fmt.Errorf("create upstream transport: %w", err)
	}
	defer upstreamTransport.CloseIdleConnections()

	healthCheckClient := &http.Client{
		Transport: upstreamTransport,
	}

	retryTransport, err := proxy.NewRetryTransport(upstreamTransport, cfg.UpstreamMaxAttempts, cfg.UpstreamRetryBaseDelay)
	if err != nil {
		return fmt.Errorf("create upstream retry transport: %w", err)
	}

	promRegistry := prometheus.NewRegistry()
	circuitBreakerMetrics := metrics.NewCircuitBreaker(promRegistry)
	rateLimiterMetrics := metrics.NewRateLimiter(promRegistry)
	authenticationMetrics := metrics.NewAuthentication(promRegistry)
	activeHealthCheckMetrics := metrics.NewActiveHealthCheck(promRegistry)
	passiveHealthCheckMetrics := metrics.NewPassiveHealth(promRegistry)
	dnsDiscoveryMetrics := metrics.NewDNSDiscovery(promRegistry)
	httpMetrics := metrics.NewHTTP(promRegistry)

	routeRuntime, err := routeRuntimeFromRoutes(
		routes,
		dnsResolver,
		retryTransport,
		healthCheckClient,
		cfg.UpstreamCircuitFailureThreshold,
		cfg.UpstreamCircuitOpenTimeout,
		limiterFactory,
		apiKeyFactory,
		jwtFactory,
		circuitBreakerMetrics,
		rateLimiterMetrics,
		authenticationMetrics,
		activeHealthCheckMetrics,
		passiveHealthCheckMetrics,
		dnsDiscoveryMetrics,
		cfg.TrustedProxyCIDRs,
		logger,
	)
	if err != nil {
		return fmt.Errorf("create route handlers: %w", err)
	}

	for providerName, provider := range providersByName {
		jwksLogger := logger.With("provider", providerName)
		routeRuntime.backgroundRunners = append(
			routeRuntime.backgroundRunners,
			&JWKSRefresher{
				cache:    provider.cache,
				interval: time.Second * 20,
				observer: &JWKSRefreshObserver{jwksLogger},
				logger:   jwksLogger,
			},
		)
	}

	gatewayHandler := gateway.New(
		routeRouter,
		routeRuntime.handlers,
		globalErrorResponder.Write,
		logger,
		httpMetrics,
	)
	requestIDHandler := requestid.Middleware(
		gatewayHandler,
		globalErrorResponder.Write,
		logger,
	)
	mux := newHTTPMux(
		requestIDHandler,
		metrics.Handler(promRegistry),
		globalErrorResponder.Write,
	)

	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           mux,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		MaxHeaderBytes:    cfg.MaxHeaderBytes,
		IdleTimeout:       cfg.IdleTimeout,
		TLSConfig:         tlsConfig,
	}
	stopBackgroundRunners := routeRuntime.startBackgroundRunners(ctx)
	defer stopBackgroundRunners()

	return serve(ctx, server, logger, cfg.ShutdownTimeout)
}

func serve(ctx context.Context, server *http.Server, logger *slog.Logger, shutdownTimeout time.Duration) error {
	shutdownSignal, stop := signal.NotifyContext(
		ctx,
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

	serveErrCh := make(chan error, 1)

	serveProtocol := "HTTP"
	listenAndServe := server.ListenAndServe

	if server.TLSConfig != nil {
		serveProtocol = "HTTPS"
		listenAndServe = func() error {
			return server.ListenAndServeTLS("", "")
		}
	}
	logger.Info(
		"starting server",
		"addr", server.Addr,
		"protocol", serveProtocol,
	)

	go func() {
		serveErrCh <- listenAndServe()
	}()

	select {
	case err := <-serveErrCh:
		if err == nil || errors.Is(err, http.ErrServerClosed) {
			return nil
		}

		return fmt.Errorf(
			"serve %s: %w",
			serveProtocol,
			err,
		)

	case <-shutdownSignal.Done():
		stop()
		logger.Info("shutdown requested")

		shutdownCtx, cancel := context.WithTimeout(
			context.Background(),
			shutdownTimeout,
		)
		defer cancel()

		if err := server.Shutdown(shutdownCtx); err != nil {
			shutdownErr := fmt.Errorf("graceful shutdown: %w", err)

			if closeErr := server.Close(); closeErr != nil {
				return errors.Join(
					shutdownErr,
					fmt.Errorf(
						"force close %s server: %w",
						serveProtocol,
						closeErr,
					),
				)
			}

			return shutdownErr
		}

		err := <-serveErrCh
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf(
				"serve %s during shutdown: %w",
				serveProtocol,
				err,
			)
		}

		return nil
	}
}

func newHTTPMux(
	gatewayHandler http.Handler,
	metricsHandler http.Handler,
	responder func(http.ResponseWriter, *http.Request, int),
) *http.ServeMux {
	mux := http.NewServeMux()
	notAllowedHandler := methodNotAllowedHandler(responder)
	mux.HandleFunc("GET /healthz", healthHandler)
	mux.HandleFunc("/healthz", notAllowedHandler)
	mux.Handle("GET /metrics", metricsHandler)
	mux.HandleFunc("/metrics", notAllowedHandler)
	mux.Handle("/", gatewayHandler)
	return mux
}

func healthHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok\n"))
}

func methodNotAllowedHandler(
	responder func(http.ResponseWriter, *http.Request, int),
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Allow", "GET, HEAD")
		if responder != nil {
			responder(w, r, http.StatusMethodNotAllowed)
		} else {
			http.Error(
				w,
				http.StatusText(http.StatusMethodNotAllowed),
				http.StatusMethodNotAllowed,
			)
		}
	}
}
