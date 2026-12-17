// SPDX-License-Identifier: MIT

package ginmw

import (
	"context"
	"net/http"
	"strings"

	"github.com/abeta-dev/go-libs/tenantguard"
	"github.com/gin-gonic/gin"
)

// FeatureGateConfig configures the Gin RequireFeature middleware.
type FeatureGateConfig struct {
	// Evaluator reports whether flagKey is enabled for tenantID.
	// A nil Evaluator fails closed unless Bypass permits the request.
	Evaluator func(ctx context.Context, tenantID, flagKey string) (bool, error)

	// TenantExtractor extracts the active tenant identifier from c.
	// Defaults to c.GetString("tenant_id") with fallback to
	// tenantguard.TenantIDFromContext(c.Request.Context()).
	TenantExtractor func(*gin.Context) string

	// Bypass optionally allows selected requests (such as health or ops routes)
	// to skip feature-flag evaluation.
	Bypass func(*gin.Context) bool

	// OnErrorFailOpen permits the request when Evaluator returns a non-nil error.
	// Defaults to false (fail-closed with HTTP 403 FEATURE_DISABLED).
	OnErrorFailOpen bool
}

// RequireFeature gates downstream Gin handlers behind flagKey.
// When disabled (or when evaluation fails and OnErrorFailOpen is false), it
// aborts with HTTP 403 JSON {"error":{"code":"FEATURE_DISABLED","message":"..."}}.
func RequireFeature(flagKey string, cfg FeatureGateConfig) gin.HandlerFunc {
	key := strings.TrimSpace(flagKey)
	return func(c *gin.Context) {
		if cfg.Bypass != nil && cfg.Bypass(c) {
			c.Next()
			return
		}
		if cfg.Evaluator == nil {
			abortFeatureDisabled(c, key)
			return
		}
		var tenantID string
		if cfg.TenantExtractor != nil {
			tenantID = strings.TrimSpace(cfg.TenantExtractor(c))
		} else {
			tenantID = defaultFeatureTenantExtractor(c)
		}
		enabled, err := cfg.Evaluator(c.Request.Context(), tenantID, key)
		if err != nil {
			if cfg.OnErrorFailOpen {
				c.Next()
				return
			}
			abortFeatureDisabled(c, key)
			return
		}
		if !enabled {
			abortFeatureDisabled(c, key)
			return
		}
		c.Next()
	}
}

func defaultFeatureTenantExtractor(c *gin.Context) string {
	if id := strings.TrimSpace(c.GetString(DefaultTenantContextKey)); id != "" {
		return id
	}
	return tenantguard.TenantIDFromContext(c.Request.Context())
}

func abortFeatureDisabled(c *gin.Context, flagKey string) {
	msg := "feature is disabled"
	if flagKey != "" {
		msg = "feature " + flagKey + " is disabled"
	}
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
		"error": gin.H{
			"code":    "FEATURE_DISABLED",
			"message": msg,
		},
	})
}
