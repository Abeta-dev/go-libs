// SPDX-License-Identifier: MIT

package ginmw

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/abeta-dev/go-libs/impersonation"
	"github.com/gin-gonic/gin"
)

// ImpersonationGuardConfig configures the Gin ImpersonationGuard middleware.
type ImpersonationGuardConfig struct {
	// Extractor inspects c and returns the active impersonation Session and true
	// when the request is running under impersonation. If Extractor is nil,
	// impersonation.SessionFromContext(c.Request.Context()) is consulted.
	Extractor func(*gin.Context) (impersonation.Session, bool)

	// Policy configures the safety rules enforced for active impersonation
	// sessions. Nil BlockedPathPrefixes or AllowedReadMethods slices inherit
	// impersonation.DefaultPolicy() defaults (pass an explicit empty slice to
	// opt out of default blocked prefixes).
	Policy impersonation.Policy

	// Now returns the current time used for session expiration checks.
	// Defaults to time.Now when nil.
	Now func() time.Time

	// OnBlocked is invoked whenever an impersonated request is denied before
	// aborting with the JSON error response.
	OnBlocked func(*gin.Context, impersonation.Session, impersonation.Decision)
}

// ImpersonationGuard enforces RFC 8693 impersonation safety policies on Gin
// routers. Non-impersonated requests pass through untouched. Impersonated
// requests have their Session attached via impersonation.WithSession, receive
// X-Impersonation-Active and X-Impersonation-Mode response headers, and are
// evaluated with impersonation.EvaluateRequest (aborting with HTTP 401
// IMPERSONATION_EXPIRED on ErrSessionExpired or HTTP 403 IMPERSONATION_BLOCKED
// on any other denial).
func ImpersonationGuard(cfg ImpersonationGuardConfig) gin.HandlerFunc {
	policy := resolveImpersonationPolicy(cfg.Policy)
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return func(c *gin.Context) {
		var (
			session impersonation.Session
			active  bool
		)
		if cfg.Extractor != nil {
			session, active = cfg.Extractor(c)
		} else {
			session, active = impersonation.SessionFromContext(c.Request.Context())
		}
		if !active {
			c.Next()
			return
		}

		c.Request = c.Request.WithContext(impersonation.WithSession(c.Request.Context(), session))

		decision := impersonation.EvaluateRequest(
			c.Request.Method,
			requestRawPath(c.Request),
			session,
			policy,
			nowFn(),
		)
		isExpired := errors.Is(decision.Err, impersonation.ErrSessionExpired)
		if isExpired {
			c.Header(impersonation.HeaderActive, "false")
		} else {
			c.Header(impersonation.HeaderActive, "true")
		}
		c.Header(impersonation.HeaderMode, impersonationModeHeader(session.Mode, policy.AllowFullMode))

		if !decision.Allowed {
			if cfg.OnBlocked != nil {
				cfg.OnBlocked(c, session, decision)
			}
			status := http.StatusForbidden
			code := "IMPERSONATION_BLOCKED"
			if isExpired {
				status = http.StatusUnauthorized
				code = "IMPERSONATION_EXPIRED"
			}
			c.AbortWithStatusJSON(status, gin.H{
				"error": gin.H{
					"code":    code,
					"message": decision.Reason,
				},
			})
			return
		}

		c.Next()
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
