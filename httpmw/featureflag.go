// SPDX-License-Identifier: MIT

package httpmw

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/abeta-dev/go-libs/tenantguard"
)

// FeatureGateConfig configures the RequireFeature middleware.
type FeatureGateConfig struct {
	// Evaluator reports whether flagKey is enabled for tenantID.
	// A nil Evaluator fails closed unless Bypass permits the request.
	Evaluator func(ctx context.Context, tenantID, flagKey string) (bool, error)

	// TenantExtractor extracts the active tenant identifier from r.
	// Defaults to tenantguard.TenantIDFromContext(r.Context()) with fallback to
	// httpmw.TenantIDFromContext(r.Context()).
	TenantExtractor func(*http.Request) string

	// Bypass optionally allows selected requests (such as health or ops routes)
	// to skip feature-flag evaluation.
	Bypass func(*http.Request) bool

	// OnErrorFailOpen permits the request when Evaluator returns a non-nil error.
	// Defaults to false (fail-closed with HTTP 403 FEATURE_DISABLED).
	OnErrorFailOpen bool

	// ErrorWriter optionally overrides the default HTTP 403 JSON error envelope
	// written when flagKey is disabled or evaluation fails closed.
	ErrorWriter ErrorWriter
}

type featureDisabledEnvelope struct {
	Error featureDisabledError `json:"error"`
}

type featureDisabledError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// RequireFeature gates downstream net/http handlers behind flagKey.
// When disabled (or when evaluation fails and OnErrorFailOpen is false), it
// responds with HTTP 403 JSON {"error":{"code":"FEATURE_DISABLED","message":"..."}}
// (or delegates to FeatureGateConfig.ErrorWriter when configured).
func RequireFeature(flagKey string, cfg FeatureGateConfig) Middleware {
	key := strings.TrimSpace(flagKey)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if cfg.Bypass != nil && cfg.Bypass(r) {
				next.ServeHTTP(w, r)
				return
			}
			if cfg.Evaluator == nil {
				writeFeatureDisabled(w, r, cfg.ErrorWriter, key)
				return
			}
			var tenantID string
			if cfg.TenantExtractor != nil {
				tenantID = strings.TrimSpace(cfg.TenantExtractor(r))
			} else {
				tenantID = tenantguard.TenantIDFromContext(r.Context())
			}
			enabled, err := cfg.Evaluator(r.Context(), tenantID, key)
			if err != nil {
				if cfg.OnErrorFailOpen {
					next.ServeHTTP(w, r)
					return
				}
				writeFeatureDisabled(w, r, cfg.ErrorWriter, key)
				return
			}
			if !enabled {
				writeFeatureDisabled(w, r, cfg.ErrorWriter, key)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func writeFeatureDisabled(w http.ResponseWriter, r *http.Request, custom ErrorWriter, flagKey string) {
	msg := "feature is disabled"
	if flagKey != "" {
		msg = "feature " + flagKey + " is disabled"
	}
	if custom != nil {
		custom(w, r, http.StatusForbidden, "FEATURE_DISABLED", msg)
		return
	}
	body, _ := json.Marshal(featureDisabledEnvelope{
		Error: featureDisabledError{
			Code:    "FEATURE_DISABLED",
			Message: msg,
		},
	})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write(body)
}
