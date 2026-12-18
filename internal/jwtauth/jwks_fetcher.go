package jwtauth

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const maxJWKSBodyBytes = 1 << 20

// JWKSFetcher holds the HTTP client and configured HTTPS endpoint for a JWKS.
type JWKSFetcher struct {
	client  *http.Client
	jwksURL *url.URL
}

// NewJWKSFetcher validates the endpoint without making a network request.
func NewJWKSFetcher(
	client *http.Client,
	jwksURL string,
) (*JWKSFetcher, error) {
	if client == nil {
		return nil, errors.New("JWKS HTTP client must not be nil")
	}
	if strings.TrimSpace(jwksURL) != jwksURL {
		return nil, errors.New("JWKS URL must not have leading or trailing whitespace")
	}
	parsedURL, err := url.Parse(jwksURL)
	if err != nil {
		return nil, errors.New("invalid JWKS URL")
	}
	if parsedURL.Scheme != "https" {
		return nil, errors.New("JWKS URL must use HTTPS")
	}
	if parsedURL.Hostname() == "" {
		return nil, errors.New("JWKS URL must have a hostname")
	}
	if parsedURL.User != nil {
		return nil, errors.New("JWKS URL must not contain user info")
	}
	if strings.Contains(jwksURL, "#") {
		return nil, errors.New("JWKS URL must not contain a fragment")
	}
	return &JWKSFetcher{
		client:  client,
		jwksURL: parsedURL,
	}, nil
}

// Fetch downloads the configured JWKS and returns usable RS256 keys by key ID.
// It returns an error if no usable keys are available.
func (f *JWKSFetcher) Fetch(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	jwksBytes, err := f.readJWKS(ctx)
	if err != nil {
		return nil, err
	}
	jwks, err := parseJWKS(jwksBytes)
	if err != nil {
		return nil, errors.New("parse JWKS failed")
	}
	jwksKeys, err := indexRS256Keys(jwks)
	if err != nil {
		return nil, errors.New("index JWKS failed")
	}
	if len(jwksKeys) == 0 {
		return nil, errors.New("JWKS contains no usable RS256 keys")
	}
	return jwksKeys, nil
}

func (f *JWKSFetcher) readJWKS(ctx context.Context) ([]byte, error) {
	response, err := f.getJWKS(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = response.Body.Close()
	}()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected JWKS response status: %d", response.StatusCode)
	}
	bytesReader := io.LimitReader(response.Body, maxJWKSBodyBytes+1)
	bytes, err := io.ReadAll(bytesReader)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, context.Canceled
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, context.DeadlineExceeded
		}
		return nil, errors.New("read JWKS response body failed")
	}
	if len(bytes) > int(maxJWKSBodyBytes) {
		return nil, fmt.Errorf("JWKS response body exceeds %d bytes", maxJWKSBodyBytes)
	}
	return bytes, err
}

func (f *JWKSFetcher) getJWKS(ctx context.Context) (*http.Response, error) {
	clientClone := *f.client
	clientClone.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}
	request, err := http.NewRequestWithContext(
		ctx,
		"GET",
		f.jwksURL.String(),
		nil,
	)
	if err != nil {
		return nil, errors.New("create JWKS request failed")
	}
	response, err := clientClone.Do(request)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, context.Canceled
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, context.DeadlineExceeded
		}
		return nil, errors.New("send JWKS request failed")
	}
	return response, nil
}
