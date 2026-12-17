// SPDX-License-Identifier: MIT

package httpmw

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/abeta-dev/go-libs/impersonation"
)

// ImpersonationGuardConfig configures the ImpersonationGuard middleware.
type ImpersonationGuardConfig struct {
	// Extractor inspects r and returns the active impersonation Session and true
	// when the request is running under impersonation. If Extractor is nil,
	// impersonation.SessionFromContext(r.Context()) is consulted.
	Extractor func(*http.Request) (impersonation.Session, bool)

	// Policy configures the safety rules enforced for active impersonation
	// sessions. Nil BlockedPathPrefixes or AllowedReadMethods slices inherit
	// impersonation.DefaultPolicy() defaults (pass an explicit empty slice to
	// opt out of default blocked prefixes).
	Policy impersonation.Policy

	// Now returns the current time used for session expiration checks.
	// Defaults to time.Now when nil.
	Now func() time.Time

	// OnBlocked is invoked whenever an impersonated request is denied before
	// writing the JSON error response.
	OnBlocked func(*http.Request, impersonation.Session, impersonation.Decision)
}

type impersonationErrorEnvelope struct {
	Error impersonationErrorDetail `json:"error"`
}

type impersonationErrorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ImpersonationGuard enforces RFC 8693 impersonation safety policies on net/http
// handlers. Non-impersonated requests pass through untouched. Impersonated
// requests have their Session attached via impersonation.WithSession, receive
// X-Impersonation-Active and X-Impersonation-Mode response headers, and are
// evaluated with impersonation.EvaluateRequest (returning HTTP 401
// IMPERSONATION_EXPIRED on ErrSessionExpired or HTTP 403 IMPERSONATION_BLOCKED
// on any other denial).
func ImpersonationGuard(cfg ImpersonationGuardConfig) Middleware {
	policy := resolveImpersonationPolicy(cfg.Policy)
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var (
				session impersonation.Session
				active  bool
			)
			if cfg.Extractor != nil {
				session, active = cfg.Extractor(r)
			} else {
				session, active = impersonation.SessionFromContext(r.Context())
			}
			if !active {
				next.ServeHTTP(w, r)
				return
			}

			r = r.WithContext(impersonation.WithSession(r.Context(), session))

			decision := impersonation.EvaluateRequest(
				r.Method,
				requestRawPath(r),
				session,
				policy,
				nowFn(),
			)
			if errors.Is(decision.Err, impersonation.ErrSessionExpired) {
				w.Header().Set(impersonation.HeaderActive, "false")
			} else {
				w.Header().Set(impersonation.HeaderActive, "true")
			}
			w.Header().Set(impersonation.HeaderMode, impersonationModeHeader(session.Mode, policy.AllowFullMode))

			if !decision.Allowed {
				if cfg.OnBlocked != nil {
					cfg.OnBlocked(r, session, decision)
				}
				writeImpersonationDenied(w, decision)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

func resolveImpersonationPolicy(p impersonation.Policy) impersonation.Policy {
	defaults := impersonation.DefaultPolicy()
	blocked := defaults.BlockedPathPrefixes
	if p.BlockedPathPrefixes != nil {
		blocked = slices.Clone(p.BlockedPathPrefixes)
	}
	readMethods := defaults.AllowedReadMethods
	if p.AllowedReadMethods != nil {
		readMethods = slices.Clone(p.AllowedReadMethods)
	}
	return impersonation.Policy{
		AllowFullMode:       p.AllowFullMode,
		BlockedPathPrefixes: blocked,
		AllowedReadMethods:  readMethods,
	}
}

func impersonationModeHeader(mode impersonation.Mode, allowFullMode bool) string {
	effective, err := impersonation.EffectiveMode(mode, allowFullMode)
	if err != nil {
		return "invalid"
	}
	return string(effective)
}

func requestRawPath(r *http.Request) string {
	if r.URL == nil {
		return "/"
	}
	if r.URL.RawPath != "" {
		return r.URL.RawPath
	}
	return r.URL.Path
}

func writeImpersonationDenied(w http.ResponseWriter, decision impersonation.Decision) {
	status := http.StatusForbidden
	code := "IMPERSONATION_BLOCKED"
	if errors.Is(decision.Err, impersonation.ErrSessionExpired) {
		status = http.StatusUnauthorized
		code = "IMPERSONATION_EXPIRED"
	}
	body, _ := json.Marshal(impersonationErrorEnvelope{
		Error: impersonationErrorDetail{
			Code:    code,
			Message: decision.Reason,
		},
	})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
