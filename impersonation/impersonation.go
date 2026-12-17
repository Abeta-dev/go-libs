// SPDX-License-Identifier: MIT

package impersonation

import (
	"context"
	"errors"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode"
)

// Mode specifies the level of access granted to an active impersonation session.
type Mode string

const (
	// ModeReadOnly permits only configured safe read methods (default: GET, HEAD, OPTIONS).
	ModeReadOnly Mode = "read_only"
	// ModeFull permits mutating HTTP methods when explicitly enabled by Policy.AllowFullMode.
	// Sensitive paths in Policy.BlockedPathPrefixes remain blocked in ModeFull.
	ModeFull Mode = "full"

	// HeaderActive is the response header indicating that a request executed under impersonation.
	HeaderActive = "X-Impersonation-Active"
	// HeaderMode is the response header reporting the effective impersonation mode.
	HeaderMode = "X-Impersonation-Mode"
)

var (
	// ErrMutationBlocked is returned when a mutating HTTP method is attempted
	// while the impersonation session is restricted to read-only access.
	ErrMutationBlocked = errors.New("impersonation: mutation blocked in read-only mode")
	// ErrPathBlocked is returned when a request targets a path prefix forbidden
	// during impersonation regardless of mode.
	ErrPathBlocked = errors.New("impersonation: target path is blocked")
	// ErrSessionExpired is returned when an impersonation session has reached
	// or passed its ExpiresAt deadline.
	ErrSessionExpired = errors.New("impersonation: session expired")
	// ErrInvalidMode is returned when an impersonation session specifies an
	// unrecognized Mode value.
	ErrInvalidMode = errors.New("impersonation: invalid mode")
	// ErrPathTraversal is returned when a request path contains traversal
	// sequences, null bytes, control characters, backslashes, or invalid encoding.
	ErrPathTraversal = errors.New("impersonation: path traversal rejected")
)

type contextKey struct{}

// Session captures an active RFC 8693 actor-subject impersonation grant.
type Session struct {
	SessionID  string    `json:"session_id"`
	ActorID    string    `json:"actor_id"`
	ActorEmail string    `json:"actor_email,omitempty"`
	SubjectID  string    `json:"subject_id"`
	TenantID   string    `json:"tenant_id,omitempty"`
	Mode       Mode      `json:"mode"`
	Reason     string    `json:"reason,omitempty"`
	ExpiresAt  time.Time `json:"expires_at,omitempty"`
}

// Policy defines safety restrictions enforced on requests executing under an
// impersonation Session.
type Policy struct {
	AllowFullMode       bool     `json:"allow_full_mode"`
	BlockedPathPrefixes []string `json:"blocked_path_prefixes,omitempty"`
	AllowedReadMethods  []string `json:"allowed_read_methods,omitempty"`
}

// Decision captures the deterministic outcome of evaluating an impersonated request.
type Decision struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason,omitempty"`
	Err     error  `json:"-"`
}

// WithSession returns a derived context carrying session.
// If ctx is nil, context.Background() is used as the parent context.
func WithSession(ctx context.Context, s Session) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, contextKey{}, s)
}

// SessionFromContext extracts the impersonation Session attached to ctx, if any.
func SessionFromContext(ctx context.Context) (Session, bool) {
	if ctx == nil {
		return Session{}, false
	}
	s, ok := ctx.Value(contextKey{}).(Session)
	return s, ok
}

// DefaultPolicy returns a fail-safe read-only Policy that disallows full mode,
// permits GET/HEAD/OPTIONS, and blocks sensitive credential, impersonation, and
// payout path prefixes.
func DefaultPolicy() Policy {
	return Policy{
		AllowFullMode: false,
		BlockedPathPrefixes: []string{
			"/auth/password",
			"/auth/mfa",
			"/admin/impersonation",
			"/billing/payouts",
		},
		AllowedReadMethods: []string{"GET", "HEAD", "OPTIONS"},
	}
}

// EffectiveMode resolves mode under allowFullMode. An empty mode defaults to
// ModeReadOnly, ModeFull is downgraded to ModeReadOnly when allowFullMode is
// false, and any unrecognized value returns ErrInvalidMode.
func EffectiveMode(mode Mode, allowFullMode bool) (Mode, error) {
	switch Mode(strings.TrimSpace(string(mode))) {
	case "", ModeReadOnly:
		return ModeReadOnly, nil
	case ModeFull:
		if allowFullMode {
			return ModeFull, nil
		}
		return ModeReadOnly, nil
	default:
		return "", ErrInvalidMode
	}
}

// NormalizePath percent-decodes and canonicalizes rawPath, rejecting traversal
// segments (".."), backslashes, control characters (including null bytes),
// invalid percent-encodings, and multi-level percent-encoded path separators
// or traversal sequences with ErrPathTraversal.
func NormalizePath(rawPath string) (string, error) {
	if rawPath == "" {
		return "/", nil
	}
	if containsUnsafeRawChar(rawPath) || hasDotDotSegment(rawPath) {
		return "", ErrPathTraversal
	}
	decoded, err := url.PathUnescape(rawPath)
	if err != nil {
		return "", ErrPathTraversal
	}
	if containsUnsafeRawChar(decoded) || hasDotDotSegment(decoded) || hasResidualEncodedTraversal(decoded) {
		return "", ErrPathTraversal
	}
	if !strings.HasPrefix(decoded, "/") {
		decoded = "/" + decoded
	}
	return path.Clean(decoded), nil
}

// EvaluateRequest deterministically evaluates whether an impersonated request
// for method and rawPath is permitted under session and policy at time now.
//
// Evaluation order (fail-closed):
//  1. Normalize rawPath -> ErrPathTraversal on traversal or unsafe characters.
//  2. Check session expiration (!session.ExpiresAt.IsZero() && !now.Before(session.ExpiresAt)) -> ErrSessionExpired.
//  3. Check policy.BlockedPathPrefixes (segment-boundary prefix match, always blocked even in ModeFull) -> ErrPathBlocked.
//  4. Resolve effective mode ("" defaults to ModeReadOnly; unknown -> ErrInvalidMode; ModeFull downgraded when !policy.AllowFullMode).
//  5. In ModeReadOnly, allow only policy.AllowedReadMethods (defaults to GET, HEAD, OPTIONS); all other methods return ErrMutationBlocked.
func EvaluateRequest(method, rawPath string, session Session, policy Policy, now time.Time) Decision {
	normalizedPath, err := NormalizePath(rawPath)
	if err != nil {
		return Decision{
			Allowed: false,
			Reason:  "request path rejected by traversal guard",
			Err:     ErrPathTraversal,
		}
	}

	if now.IsZero() {
		now = time.Now().UTC()
	}
	if !session.ExpiresAt.IsZero() && !now.Before(session.ExpiresAt) {
		return Decision{
			Allowed: false,
			Reason:  "impersonation session has expired",
			Err:     ErrSessionExpired,
		}
	}

	if isPathBlocked(normalizedPath, policy.BlockedPathPrefixes) {
		return Decision{
			Allowed: false,
			Reason:  "target path is blocked during impersonation",
			Err:     ErrPathBlocked,
		}
	}

	effectiveMode, err := EffectiveMode(session.Mode, policy.AllowFullMode)
	if err != nil {
		return Decision{
			Allowed: false,
			Reason:  "impersonation mode is invalid",
			Err:     ErrInvalidMode,
		}
	}

	if effectiveMode == ModeFull {
		return Decision{
			Allowed: true,
			Reason:  "allowed in full impersonation mode",
		}
	}

	if !isAllowedReadMethod(method, policy.AllowedReadMethods) {
		return Decision{
			Allowed: false,
			Reason:  "mutating requests are blocked in read-only impersonation mode",
			Err:     ErrMutationBlocked,
		}
	}

	return Decision{
		Allowed: true,
		Reason:  "allowed in read-only impersonation mode",
	}
}

func containsUnsafeRawChar(s string) bool {
	for _, r := range s {
		if r == '\\' || unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func hasDotDotSegment(p string) bool {
	for seg := range strings.SplitSeq(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func hasResidualEncodedTraversal(s string) bool {
	lower := strings.ToLower(s)
	return strings.Contains(lower, "%25") ||
		strings.Contains(lower, "%2e") ||
		strings.Contains(lower, "%2f") ||
		strings.Contains(lower, "%5c") ||
		strings.Contains(lower, "%00")
}

func isPathBlocked(normalizedPath string, prefixes []string) bool {
	lowerPath := strings.ToLower(normalizedPath)
	for _, rawPrefix := range prefixes {
		if strings.TrimSpace(rawPrefix) == "" {
			continue
		}
		prefix, err := NormalizePath(rawPrefix)
		if err != nil {
			// Fail closed if a configured security block prefix is malformed.
			return true
		}
		if prefix == "/" {
			return true
		}
		lowerPrefix := strings.ToLower(prefix)
		if lowerPath == lowerPrefix || strings.HasPrefix(lowerPath, lowerPrefix+"/") {
			return true
		}
	}
	return false
}

func isAllowedReadMethod(method string, allowed []string) bool {
	m := strings.ToUpper(strings.TrimSpace(method))
	if m == "" {
		return false
	}
	if len(allowed) == 0 {
		return m == "GET" || m == "HEAD" || m == "OPTIONS"
	}
	for _, a := range allowed {
		if m == strings.ToUpper(strings.TrimSpace(a)) {
			return true
		}
	}
	return false
}
