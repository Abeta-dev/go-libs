// SPDX-License-Identifier: MIT

package impersonation

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func FuzzMatchPath(f *testing.F) {
	seeds := []struct {
		rawPath string
		pattern string
	}{
		{"/api/v1/reports/123/preview", "/api/v1/reports/{id}/preview"},
		{"/api/v1/users/42/export", "/api/v1/users/:id/export"},
		{"/auth/password", "/auth/password"},
		{"/auth/../api/v1/reports", "/api/v1/reports"},
		{"/api/%2e%2e/auth/mfa", "/api/*/auth/mfa"},
		{"/api/%252e%252e/auth/mfa", "/api/*"},
		{"/api\\auth\\password", "/api/*"},
		{"/api/v1/\x00/secret", "/api/v1/*"},
		{"/v1/integrations/google/oauth/url", "/oauth/url"},
		{"", "/"},
	}
	for _, s := range seeds {
		f.Add(s.rawPath, s.pattern)
	}

	f.Fuzz(func(t *testing.T, rawPath, pattern string) {
		norm, err := NormalizePath(rawPath)
		if err != nil {
			if !errors.Is(err, ErrPathTraversal) {
				t.Fatalf("NormalizePath(%q) returned non-ErrPathTraversal error: %v", rawPath, err)
			}
			return
		}
		if !strings.HasPrefix(norm, "/") {
			t.Fatalf("NormalizePath(%q) returned non-rooted path %q", rawPath, norm)
		}
		if strings.Contains(norm, "\\") || strings.Contains(norm, "\x00") || hasDotDotSegment(norm) {
			t.Fatalf("NormalizePath(%q) returned unsafe normalized path %q", rawPath, norm)
		}

		_ = isPathBlocked(norm, []string{pattern})
		_ = isPathSuffixBlocked(norm, []string{pattern})
		_ = isAllowedReadOnlyPostPath(norm, []string{pattern})
	})
}

func FuzzEvaluateRequest(f *testing.F) {
	f.Add("GET", "/api/v1/items", string(ModeReadOnly), false)
	f.Add("POST", "/api/v1/items", string(ModeReadOnly), false)
	f.Add("POST", "/api/v1/reports/42/preview", string(ModeReadOnly), false)
	f.Add("POST", "/auth/password", string(ModeFull), true)
	f.Add("GET", "/integrations/slack/oauth/url", string(ModeFull), true)
	f.Add("DELETE", "/api/%2e%2e/admin", string(ModeFull), true)
	f.Add("GET", "/api/v1/items", "unknown_mode", true)

	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, method, rawPath, mode string, allowFull bool) {
		policy := ResolvePolicy(Policy{
			AllowFullMode:            allowFull,
			BlockedPathPrefixes:      []string{"/auth/password", "/admin/impersonation"},
			BlockedPathSuffixes:      []string{"/oauth/url"},
			AllowedReadOnlyPostPaths: []string{"/api/v1/reports/{id}/preview", "/auth/password"},
		})
		session := Session{
			SessionID: "sess-fuzz",
			ActorID:   "admin-1",
			SubjectID: "user-1",
			Mode:      Mode(mode),
			ExpiresAt: now.Add(time.Hour),
		}

		dec := EvaluateRequest(method, rawPath, session, policy, now)
		if !dec.Allowed {
			return
		}

		// Security invariants: allowed requests must have clean normalized paths and must never hit blocked prefixes/suffixes.
		norm, err := NormalizePath(rawPath)
		if err != nil {
			t.Fatalf("EvaluateRequest allowed unsafe path %q: %v", rawPath, err)
		}
		if isPathBlocked(norm, policy.BlockedPathPrefixes) || isPathSuffixBlocked(norm, policy.BlockedPathSuffixes) {
			t.Fatalf("EvaluateRequest allowed blocked path %q (norm=%q)", rawPath, norm)
		}
		if _, modeErr := EffectiveMode(session.Mode, policy.AllowFullMode); modeErr != nil {
			t.Fatalf("EvaluateRequest allowed invalid mode %q", mode)
		}
	})
}
