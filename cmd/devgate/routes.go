package main

import (
	"fmt"
	"maps"
	"net/url"
	"slices"

	"github.com/chyioishi/devgate/internal/config"
	"github.com/chyioishi/devgate/internal/router"
)

func routesFromConfig(routeConfigs []config.RouteConfig) ([]router.Route, error) {
	routes := make([]router.Route, 0, len(routeConfigs))
	for _, routeConfig := range routeConfigs {
		routeUpstream, err := upstreamFromConfig(routeConfig)
		if err != nil {
			return nil, err
		}
		var directResponse *router.DirectResponse
		if routeConfig.DirectResponse != nil {
			directResponse = &router.DirectResponse{
				StatusCode: routeConfig.DirectResponse.StatusCode,
				Body:       routeConfig.DirectResponse.Body,
			}
		}
		var redirect *router.Redirect
		if routeConfig.Redirect != nil {
			redirect = &router.Redirect{
				StatusCode: routeConfig.Redirect.StatusCode,
				Location:   routeConfig.Redirect.Location,
			}
		}
		requestHeaders := headerTransformPolicyFromConfig(
			routeConfig.RequestHeaders,
		)
		responseHeaders := headerTransformPolicyFromConfig(
			routeConfig.ResponseHeaders,
		)
		rateLimit, err := rateLimitPolicyFromConfig(routeConfig.RateLimit)
		if err != nil {
			return nil, fmt.Errorf(
				"map rate limit from config for route %q: %w",
				routeConfig.Name,
				err,
			)
		}
		route := router.Route{
			Name:                routeConfig.Name,
			Protocol:            router.Protocol(routeConfig.Protocol),
			PathPrefix:          routeConfig.PathPrefix,
			PathExact:           routeConfig.PathExact,
			HeaderMatches:       headerMatchesFromConfig(routeConfig.HeaderMatches),
			Methods:             slices.Clone(routeConfig.Methods),
			Hosts:               slices.Clone(routeConfig.Hosts),
			Priority:            routeConfig.Priority,
			Upstream:            routeUpstream,
			DirectResponse:      directResponse,
			Redirect:            redirect,
			ErrorResponses:      errorResponsesFromConfig(routeConfig.ErrorResponses),
			RequestHeaders:      requestHeaders,
			ResponseHeaders:     responseHeaders,
			RateLimit:           rateLimit,
			StripPathPrefix:     routeConfig.StripPathPrefix,
			RequestTimeout:      routeConfig.RequestTimeout,
			MaxRequestBodyBytes: routeConfig.MaxRequestBodyBytes,
			Authentication:      authenticationPolicyFromConfig(routeConfig.Authentication),
		}
		routes = append(routes, route)
	}

	return routes, nil
}

func headerTransformPolicyFromConfig(headerConfig *config.HeaderTransformConfig) *router.HeaderTransformPolicy {
	if headerConfig == nil {
		return nil
	}
	return &router.HeaderTransformPolicy{
		Set:    maps.Clone(headerConfig.Set),
		Remove: slices.Clone(headerConfig.Remove),
	}
}

func headerMatchesFromConfig(configHeaderMatches []config.HeaderMatchConfig) []router.HeaderMatch {
	if len(configHeaderMatches) == 0 {
		return nil
	}
	routeHeaderMatches := make(
		[]router.HeaderMatch,
		0,
		len(configHeaderMatches),
	)
	for _, header := range configHeaderMatches {
		routeHeaderMatch := router.HeaderMatch{
			Name:  header.Name,
			Exact: header.Exact,
		}
		routeHeaderMatches = append(routeHeaderMatches, routeHeaderMatch)
	}

	return routeHeaderMatches
}

func upstreamFromConfig(routeConfig config.RouteConfig) (*router.Upstream, error) {
	if routeConfig.Upstream != nil && routeConfig.UpstreamURL != "" {
		return nil, fmt.Errorf("both upstream and upstream URL are configured for route %q", routeConfig.Name)
	}
	if routeConfig.Upstream == nil && routeConfig.UpstreamURL == "" {
		return nil, nil
	}

	if routeConfig.UpstreamURL != "" {
		upstreamURL, err := url.Parse(routeConfig.UpstreamURL)
		if err != nil {
			return nil, fmt.Errorf("parse upstream URL for route %q: %w", routeConfig.Name, err)
		}
		routeUpstream := &router.Upstream{
			LoadBalancing: router.LoadBalancingPolicyRoundRobin,
			Endpoints:     []url.URL{*upstreamURL},
		}
		return routeUpstream, nil
	}
	if routeConfig.Upstream != nil {
		if routeConfig.Upstream.Discovery == nil {
			return nil, fmt.Errorf("no discovery configuration for upstream of route %q", routeConfig.Name)
		}
		var loadBalancing router.LoadBalancingPolicy
		switch routeConfig.Upstream.LoadBalancing {
		case "", config.LoadBalancingPolicyRoundRobin:
			loadBalancing = router.LoadBalancingPolicyRoundRobin
		case config.LoadBalancingPolicyRandom:
			loadBalancing = router.LoadBalancingPolicyRandom
		case config.LoadBalancingPolicyLeastRequests:
			loadBalancing = router.LoadBalancingPolicyLeastRequests
		default:
			return nil, fmt.Errorf(
				"invalid load balancing policy %q for route %q",
				routeConfig.Upstream.LoadBalancing,
				routeConfig.Name,
			)
		}
		routeUpstream := &router.Upstream{
			LoadBalancing: loadBalancing,
		}
		discovery := routeConfig.Upstream.Discovery

		switch {
		case discovery.Static != nil && discovery.DNS != nil:
			return nil, fmt.Errorf(
				"multiple discovery configurations for upstream of route %q",
				routeConfig.Name,
			)
		case discovery.Static == nil && discovery.DNS == nil:
			return nil, fmt.Errorf(
				"no discovery source for upstream of route %q",
				routeConfig.Name,
			)
		case discovery.DNS != nil:
			routeUpstream.DNSDiscovery = &router.DNSDiscoveryPolicy{
				RefreshInterval: discovery.DNS.RefreshInterval,
				LookupTimeout:   discovery.DNS.LookupTimeout,
			}
			parsedEndpoint, err := url.Parse(discovery.DNS.URL)
			if err != nil {
				return nil, fmt.Errorf(
					"parse DNS discovery URL for route %q: %w",
					routeConfig.Name,
					err,
				)
			}
			routeUpstream.Endpoints = []url.URL{*parsedEndpoint}
		case discovery.Static != nil:
			routeUpstream.Endpoints = make(
				[]url.URL,
				len(discovery.Static.Endpoints),
			)
			for i, endpointConfig := range discovery.Static.Endpoints {
				parsedEndpoint, err := url.Parse(endpointConfig.URL)
				if err != nil {
					return nil, fmt.Errorf(
						"parse upstream endpoint [%d] for route %q: %w",
						i,
						routeConfig.Name,
						err,
					)
				}
				routeUpstream.Endpoints[i] = *parsedEndpoint
			}
		}
		activeHealthCheck := activeHealthCheckPolicyFromConfig(
			routeConfig.Upstream.ActiveHealthCheck,
		)
		passiveHealthCheck := passiveHealthCheckPolicyFromConfig(
			routeConfig.Upstream.PassiveHealthCheck,
		)
		routeUpstream.ActiveHealthCheck = activeHealthCheck
		routeUpstream.PassiveHealthCheck = passiveHealthCheck
		return routeUpstream, nil
	}

	return nil, nil
}

func activeHealthCheckPolicyFromConfig(
	cfg *config.ActiveHealthCheckConfig,
) *router.ActiveHealthCheckPolicy {
	if cfg == nil {
		return nil
	}
	return &router.ActiveHealthCheckPolicy{
		Path:                cfg.Path,
		Interval:            cfg.Interval,
		Timeout:             cfg.Timeout,
		HealthyThreshold:    cfg.HealthyThreshold,
		UnhealthyThreshold:  cfg.UnhealthyThreshold,
		MaxConcurrentProbes: cfg.MaxConcurrentProbes,
	}
}

func passiveHealthCheckPolicyFromConfig(
	cfg *config.PassiveHealthCheckConfig,
) *router.PassiveHealthCheckPolicy {
	if cfg == nil {
		return nil
	}
	return &router.PassiveHealthCheckPolicy{
		ConsecutiveFailures: cfg.ConsecutiveFailures,
		EjectionDuration:    cfg.EjectionDuration,
	}
}

func errorResponsesFromConfig(configErrorResponses map[int]config.ErrorResponseConfig) map[int]router.ErrorResponse {
	if len(configErrorResponses) == 0 {
		return nil
	}
	errorResponses := make(map[int]router.ErrorResponse, len(configErrorResponses))
	for statusCode, configErrorResponse := range configErrorResponses {
		errorResponses[statusCode] = router.ErrorResponse{
			Body:    configErrorResponse.Body,
			Headers: maps.Clone(configErrorResponse.Headers),
		}
	}
	return errorResponses
}

func rateLimitPolicyFromConfig(
	cfg *config.RateLimitConfig,
) (*router.RateLimitPolicy, error) {
	if cfg == nil {
		return nil, nil
	}
	var limiterBackend router.RateLimitBackend

	switch cfg.Backend {
	case config.RateLimitBackendLocal, "":
		limiterBackend = router.RateLimitBackendLocal
	case config.RateLimitBackendRedis:
		limiterBackend = router.RateLimitBackendRedis
	default:
		return nil, fmt.Errorf(
			"invalid rate limit backend %q",
			cfg.Backend,
		)
	}
	return &router.RateLimitPolicy{
		Backend:           limiterBackend,
		RequestsPerSecond: cfg.RequestsPerSecond,
		Burst:             cfg.Burst,
	}, nil
}

func authenticationPolicyFromConfig(
	authConfig *config.AuthenticationConfig,
) *router.AuthenticationPolicy {
	if authConfig == nil {
		return nil
	}
	routeAuthPolicy := &router.AuthenticationPolicy{}
	if authConfig.APIKey != nil {
		routeAuthPolicy.APIKey = &router.APIKeyAuthenticationPolicy{}
		credentialsClone := slices.Clone(authConfig.APIKey.Credentials)
		routeAuthPolicy.APIKey.Header = authConfig.APIKey.Header
		routeAuthPolicy.APIKey.Credentials = credentialsClone
	}
	if authConfig.JWT != nil {
		routeAuthPolicy.JWT = &router.JWTAuthenticationPolicy{}
		routeAuthPolicy.JWT.Provider = authConfig.JWT.Provider
	}
	return routeAuthPolicy
}
