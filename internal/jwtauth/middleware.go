package jwtauth

import (
	"errors"
	"net/http"
	"strings"
	"unicode"

	"github.com/chyioishi/devgate/internal/identity"
)

// ErrorResponder writes an authentication error response with the given status.
type ErrorResponder func(
	http.ResponseWriter,
	*http.Request,
	int,
)

// Observer records JWT authentication outcomes.
// Implementations must support concurrent requests.
type Observer interface {
	RecordAuthenticatedRequest()
	RecordRejectedRequest()
}

// NewMiddleware requires a valid Bearer JWT, then calls next with the verified
// identity in the request context and without the Authorization header.
// A nil errorResponder uses http.Error. A nil observer disables reporting.
func NewMiddleware(
	next http.Handler,
	verifier *Verifier,
	errorResponder ErrorResponder,
	observer Observer,
) (http.Handler, error) {
	if next == nil {
		return nil, errors.New("http handler was not provided")
	}
	if verifier == nil {
		return nil, errors.New("jwt verifier was not provided")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, exists := bearerToken(r.Header)
		if !exists {
			writeUnauthorized(w, r, errorResponder, observer)
			return
		}
		verifiedIdentity, err := verifier.Verify(token)
		if err != nil {
			writeUnauthorized(w, r, errorResponder, observer)
			return
		}
		ctxIdentity := identity.Identity{
			Issuer:  verifiedIdentity.Issuer,
			Subject: verifiedIdentity.Subject,
			Method:  identity.MethodJWT,
		}
		ctx := identity.NewContext(r.Context(), ctxIdentity)
		r.Header.Del("Authorization")
		if observer != nil {
			observer.RecordAuthenticatedRequest()
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	},
	), nil
}

func bearerToken(header http.Header) (string, bool) {
	headerValues := header.Values("Authorization")
	if len(headerValues) != 1 {
		return "", false
	}
	token := headerValues[0]
	before, after, found := strings.Cut(token, " ")
	if !found {
		return "", false
	}
	if !strings.EqualFold(before, "Bearer") {
		return "", false
	}
	after = strings.TrimLeft(after, " ")
	if after == "" || strings.Contains(after, ",") {
		return "", false
	}
	if strings.IndexFunc(after, unicode.IsSpace) >= 0 {
		return "", false
	}
	return after, true
}

func writeUnauthorized(
	w http.ResponseWriter,
	r *http.Request,
	errorResponder ErrorResponder,
	observer Observer,
) {
	if observer != nil {
		observer.RecordRejectedRequest()
	}
	w.Header().Set("WWW-Authenticate", "Bearer")
	if errorResponder != nil {
		errorResponder(w, r, http.StatusUnauthorized)
		return
	}
	http.Error(
		w,
		http.StatusText(http.StatusUnauthorized),
		http.StatusUnauthorized,
	)
}
