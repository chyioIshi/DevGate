package config

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
)

type LogFormat string
type LogLevel string

const (
	LogFormatText LogFormat = "text"
	LogFormatJSON LogFormat = "json"

	LogLevelDebug LogLevel = "debug"
	LogLevelInfo  LogLevel = "info"
	LogLevelWarn  LogLevel = "warn"
	LogLevelError LogLevel = "error"
)

type Config struct {
	HTTPAddr                        string        `env:"DEVGATE_HTTP_ADDR"`
	ReadHeaderTimeout               time.Duration `env:"DEVGATE_READ_HEADER_TIMEOUT"`
	MaxHeaderBytes                  int           `env:"DEVGATE_MAX_HEADER_BYTES"`
	IdleTimeout                     time.Duration `env:"DEVGATE_IDLE_TIMEOUT"`
	ShutdownTimeout                 time.Duration `env:"DEVGATE_SHUTDOWN_TIMEOUT"`
	ConfigFile                      string        `env:"DEVGATE_CONFIG_FILE"`
	Routes                          []RouteConfig
	LogFormat                       LogFormat      `env:"DEVGATE_LOG_FORMAT"`
	LogLevel                        LogLevel       `env:"DEVGATE_LOG_LEVEL"`
	TLSCertFile                     string         `env:"DEVGATE_TLS_CERT_FILE"`
	TLSKeyFile                      string         `env:"DEVGATE_TLS_KEY_FILE"`
	UpstreamMaxIdleConns            int            `env:"DEVGATE_UPSTREAM_MAX_IDLE_CONNS"`
	UpstreamMaxIdleConnsPerHost     int            `env:"DEVGATE_UPSTREAM_MAX_IDLE_CONNS_PER_HOST"`
	UpstreamMaxConnsPerHost         int            `env:"DEVGATE_UPSTREAM_MAX_CONNS_PER_HOST"`
	UpstreamIdleConnTimeout         time.Duration  `env:"DEVGATE_UPSTREAM_IDLE_CONN_TIMEOUT"`
	UpstreamResponseHeaderTimeout   time.Duration  `env:"DEVGATE_UPSTREAM_RESPONSE_HEADER_TIMEOUT"`
	UpstreamMaxAttempts             int            `env:"DEVGATE_UPSTREAM_MAX_ATTEMPTS"`
	UpstreamRetryBaseDelay          time.Duration  `env:"DEVGATE_UPSTREAM_RETRY_BASE_DELAY"`
	UpstreamCircuitFailureThreshold int            `env:"DEVGATE_UPSTREAM_CIRCUIT_FAILURE_THRESHOLD"`
	UpstreamCircuitOpenTimeout      time.Duration  `env:"DEVGATE_UPSTREAM_CIRCUIT_OPEN_TIMEOUT"`
	TrustedProxyCIDRs               []netip.Prefix `env:"DEVGATE_TRUSTED_PROXY_CIDRS" envSeparator:","`
	ErrorResponses                  map[int]ErrorResponseConfig
	Redis                           RedisConfig
	APIKeys                         map[string]APIKeyDigest
	JWTProviders                    map[string]JWTProviderConfig
}

// RedisConfig configures the shared Redis connection used by distributed
// gateway features.
type RedisConfig struct {
	Addr         string        `env:"DEVGATE_REDIS_ADDR"`
	Username     string        `env:"DEVGATE_REDIS_USERNAME"`
	Password     string        `env:"DEVGATE_REDIS_PASSWORD"`
	DB           int           `env:"DEVGATE_REDIS_DB"`
	DialTimeout  time.Duration `env:"DEVGATE_REDIS_DIAL_TIMEOUT"`
	ReadTimeout  time.Duration `env:"DEVGATE_REDIS_READ_TIMEOUT"`
	WriteTimeout time.Duration `env:"DEVGATE_REDIS_WRITE_TIMEOUT"`
	KeyPrefix    string        `env:"DEVGATE_REDIS_KEY_PREFIX"`
}

func (c Config) validate() error {
	if c.HTTPAddr == "" {
		return errors.New("http address must not be empty")
	}
	if c.ReadHeaderTimeout <= 0 {
		return errors.New("read header timeout must be positive")
	}
	if c.MaxHeaderBytes <= 0 {
		return errors.New("max request header bytes must be positive")
	}
	if c.IdleTimeout <= 0 {
		return errors.New("idle timeout must be positive")
	}
	if c.ShutdownTimeout <= 0 {
		return errors.New("shutdown timeout must be positive")
	}
	if strings.TrimSpace(c.ConfigFile) == "" {
		return errors.New("config file path must not be empty")
	}
	switch c.LogFormat {
	case LogFormatJSON, LogFormatText:
	default:
		return fmt.Errorf("invalid log format: %q, must be 'json' or 'text'", c.LogFormat)
	}
	switch c.LogLevel {
	case LogLevelInfo, LogLevelWarn, LogLevelError, LogLevelDebug:
	default:
		return fmt.Errorf("invalid log level: %q, must be 'info', 'warn', 'error', 'debug'", c.LogLevel)
	}

	configuredCert := c.TLSCertFile != ""
	configuredKey := c.TLSKeyFile != ""
	if configuredCert != configuredKey {
		return errors.New("TLS certificate and key files must be configured together")
	}

	if c.UpstreamMaxIdleConns <= 0 {
		return errors.New("upstream max idle connections must be positive")
	}
	if c.UpstreamMaxIdleConnsPerHost <= 0 {
		return errors.New("upstream max idle connections per host must be positive")
	}
	if c.UpstreamMaxConnsPerHost <= 0 {
		return errors.New("upstream max connections per host must be positive")
	}
	if c.UpstreamIdleConnTimeout <= 0 {
		return errors.New("upstream idle connection timeout must be positive")
	}
	if c.UpstreamResponseHeaderTimeout <= 0 {
		return errors.New("upstream response header timeout must be positive")
	}
	if c.UpstreamMaxAttempts < 1 || c.UpstreamMaxAttempts > 5 {
		return errors.New("upstream max attempts must be between 1 and 5")
	}
	if c.UpstreamRetryBaseDelay <= 0 {
		return errors.New("upstream retry base delay must be positive")
	}
	if c.UpstreamCircuitFailureThreshold < 1 {
		return errors.New("upstream circuit failure threshold must be positive")
	}
	if c.UpstreamCircuitOpenTimeout <= 0 {
		return errors.New("upstream circuit open timeout must be positive")
	}
	for _, cidr := range c.TrustedProxyCIDRs {
		if !cidr.IsValid() {
			return fmt.Errorf(
				"trusted proxy CIDR %v is invalid",
				cidr,
			)
		}
		if cidr != cidr.Masked() {
			return fmt.Errorf(
				"trusted proxy CIDR %v must be masked as %v",
				cidr,
				cidr.Masked(),
			)
		}
		if cidr.Bits() == 0 {
			return fmt.Errorf(
				"trusted proxy CIDR %v must not trust all addresses",
				cidr,
			)
		}
	}
	if c.Redis.DB < 0 {
		return errors.New("redis db must be non-negative")
	}
	if strings.TrimSpace(c.Redis.Addr) != "" {
		if c.Redis.DialTimeout <= 0 {
			return errors.New("redis dial timeout must be positive")
		}
		if c.Redis.ReadTimeout <= 0 {
			return errors.New("redis read timeout must be positive")
		}
		if c.Redis.WriteTimeout <= 0 {
			return errors.New("redis write timeout must be positive")
		}
	}
	if strings.TrimSpace(c.Redis.KeyPrefix) == "" {
		return errors.New("redis key prefix must not be empty")
	}
	return nil
}

func Load() (Config, error) {
	redisConfig := RedisConfig{
		DialTimeout:  time.Second,
		ReadTimeout:  200 * time.Millisecond,
		WriteTimeout: 200 * time.Millisecond,
		KeyPrefix:    "devgate",
	}
	config := Config{
		HTTPAddr:                        ":8080",
		ReadHeaderTimeout:               5 * time.Second,
		MaxHeaderBytes:                  64 * 1024,
		IdleTimeout:                     60 * time.Second,
		ShutdownTimeout:                 10 * time.Second,
		ConfigFile:                      "devgate.yaml",
		LogFormat:                       LogFormatText,
		LogLevel:                        LogLevelInfo,
		UpstreamMaxIdleConns:            100,
		UpstreamMaxIdleConnsPerHost:     20,
		UpstreamMaxConnsPerHost:         100,
		UpstreamIdleConnTimeout:         90 * time.Second,
		UpstreamResponseHeaderTimeout:   10 * time.Second,
		UpstreamMaxAttempts:             2,
		UpstreamRetryBaseDelay:          100 * time.Millisecond,
		UpstreamCircuitFailureThreshold: 5,
		UpstreamCircuitOpenTimeout:      30 * time.Second,
		Redis:                           redisConfig,
	}

	if err := env.Parse(&config); err != nil {
		return Config{}, fmt.Errorf("parse environment: %w", err)
	}
	if err := config.validate(); err != nil {
		return Config{}, fmt.Errorf("validate config: %w", err)
	}

	routesConfig, err := loadConfigFile(config.ConfigFile)
	if err != nil {
		return Config{}, fmt.Errorf("load route configuration: %w", err)
	}
	err = routesConfig.validateAuthentication()
	if err != nil {
		return Config{}, fmt.Errorf("validate route configuration: %w", err)
	}
	apiKeyDigests, err := resolveAPIKeys(routesConfig.APIKeys, os.LookupEnv)
	if err != nil {
		return Config{}, fmt.Errorf("resolve API keys: %w", err)
	}

	config.Routes = routesConfig.Routes
	config.ErrorResponses = routesConfig.ErrorResponses
	config.APIKeys = apiKeyDigests
	config.JWTProviders = routesConfig.JWTProviders

	return config, nil
}
