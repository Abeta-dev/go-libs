// SPDX-License-Identifier: MIT

package ginmw

import (
	"errors"
	"net/http"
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
	// aborting with the error response.
	OnBlocked func(*gin.Context, impersonation.Session, impersonation.Decision)

	// OnDeniedWriter optionally overrides the default JSON error response written
	// when an impersonated request is denied. The middleware always calls c.Abort()
	// after invoking OnDeniedWriter so downstream handlers never execute.
	OnDeniedWriter func(c *gin.Context, session impersonation.Session, decision impersonation.Decision)
}

// ImpersonationGuard enforces RFC 8693 impersonation safety policies on Gin
// routers. Non-impersonated requests pass through untouched. Impersonated
// requests have their Session attached via impersonation.WithSession, receive
// X-Impersonation-Active and X-Impersonation-Mode response headers, and are
// evaluated with impersonation.EvaluateRequest (aborting with HTTP 401
// IMPERSONATION_EXPIRED on ErrSessionExpired or HTTP 403 IMPERSONATION_BLOCKED
// on any other denial).
func ImpersonationGuard(cfg ImpersonationGuardConfig) gin.HandlerFunc {
	policy := impersonation.ResolvePolicy(cfg.Policy)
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
			impersonation.RequestRawPath(c.Request.URL),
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
		c.Header(impersonation.HeaderMode, impersonation.ModeHeader(session.Mode, policy.AllowFullMode))

		if !decision.Allowed {
			if cfg.OnBlocked != nil {
				cfg.OnBlocked(c, session, decision)
			}
			if cfg.OnDeniedWriter != nil {
				cfg.OnDeniedWriter(c, session, decision)
				c.Abort()
				return
			}
			status := http.StatusForbidden
			code := impersonation.ErrorCodeBlocked
			if isExpired {
				status = http.StatusUnauthorized
				code = impersonation.ErrorCodeExpired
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
