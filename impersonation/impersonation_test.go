// SPDX-License-Identifier: MIT

package impersonation_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/impersonation"
)

func TestSessionContext(t *testing.T) {
	t.Parallel()

	if _, ok := impersonation.SessionFromContext(context.TODO()); ok {
		t.Fatal("expected no session on empty context")
	}

	var nilCtx context.Context
	if _, ok := impersonation.SessionFromContext(nilCtx); ok {
		t.Fatal("expected no session on nil context")
	}

	want := impersonation.Session{
		SessionID:  "imp-001",
		ActorID:    "actor-1",
		ActorEmail: "ops@example.com",
		SubjectID:  "user-42",
		TenantID:   "tenant-a",
		Mode:       impersonation.ModeReadOnly,
		Reason:     "support ticket #1042",
		ExpiresAt:  time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC),
	}

	ctxFromNil := impersonation.WithSession(nilCtx, want)
	got, ok := impersonation.SessionFromContext(ctxFromNil)
	if !ok || got != want {
		t.Fatalf("WithSession(nil) round-trip mismatch: ok=%t got=%+v want=%+v", ok, got, want)
	}

	ctx := impersonation.WithSession(context.Background(), want)
	got, ok = impersonation.SessionFromContext(ctx)
	if !ok || got != want {
		t.Fatalf("WithSession round-trip mismatch: ok=%t got=%+v want=%+v", ok, got, want)
	}
}

func TestDefaultPolicy(t *testing.T) {
	t.Parallel()

	p1 := impersonation.DefaultPolicy()
	if p1.AllowFullMode {
		t.Fatal("DefaultPolicy must disable AllowFullMode")
	}
	if len(p1.AllowedReadMethods) != 3 {
		t.Fatalf("unexpected AllowedReadMethods: %v", p1.AllowedReadMethods)
	}
	if len(p1.BlockedPathPrefixes) != 4 {
		t.Fatalf("unexpected BlockedPathPrefixes: %v", p1.BlockedPathPrefixes)
	}

	// Mutating p1 must not affect subsequent calls to DefaultPolicy.
	p1.BlockedPathPrefixes[0] = "/mutated"
	p2 := impersonation.DefaultPolicy()
	if p2.BlockedPathPrefixes[0] != "/auth/password" {
		t.Fatalf("DefaultPolicy returned shared slice: %v", p2.BlockedPathPrefixes)
	}

	resolved := impersonation.ResolvePolicy(impersonation.Policy{AllowFullMode: true})
	if !resolved.AllowFullMode || len(resolved.BlockedPathPrefixes) != 4 || len(resolved.AllowedReadMethods) != 3 {
		t.Fatalf("ResolvePolicy partial defaults mismatch: %+v", resolved)
	}
	customBlocked := []string{"/custom"}
	customMethods := []string{"GET"}
	resolvedCustom := impersonation.ResolvePolicy(impersonation.Policy{
		BlockedPathPrefixes: customBlocked,
		AllowedReadMethods:  customMethods,
	})
	customBlocked[0] = "/mutated"
	if resolvedCustom.BlockedPathPrefixes[0] != "/custom" || len(resolvedCustom.AllowedReadMethods) != 1 {
		t.Fatalf("ResolvePolicy clone mismatch: %+v", resolvedCustom)
	}

	if got := impersonation.ModeHeader(impersonation.ModeFull, true); got != "full" {
		t.Fatalf("ModeHeader(full,true) = %q", got)
	}
	if got := impersonation.ModeHeader(impersonation.Mode("bogus"), true); got != "invalid" {
		t.Fatalf("ModeHeader(bogus,true) = %q", got)
	}
	if got := impersonation.RequestRawPath(nil); got != "/" {
		t.Fatalf("RequestRawPath(nil) = %q", got)
	}
	if got := impersonation.RequestRawPath(&url.URL{Path: "/a/b", RawPath: "/a/%2e%2e/b"}); got != "/a/%2e%2e/b" {
		t.Fatalf("RequestRawPath(RawPath) = %q", got)
	}
	if got := impersonation.RequestRawPath(&url.URL{Path: "/a/b"}); got != "/a/b" {
		t.Fatalf("RequestRawPath(Path) = %q", got)
	}
	if got := impersonation.RequestRawPath(&url.URL{Path: "/items/100%"}); got != "/items/100%25" {
		t.Fatalf("RequestRawPath(percent) = %q, want /items/100%%25", got)
	}
}

func TestEffectiveMode(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		mode          impersonation.Mode
		allowFullMode bool
		want          impersonation.Mode
		wantErr       error
	}{
		{name: "empty defaults to read_only", mode: "", allowFullMode: false, want: impersonation.ModeReadOnly},
		{name: "whitespace defaults to read_only", mode: "  ", allowFullMode: true, want: impersonation.ModeReadOnly},
		{name: "explicit read_only", mode: impersonation.ModeReadOnly, allowFullMode: true, want: impersonation.ModeReadOnly},
		{name: "full allowed", mode: impersonation.ModeFull, allowFullMode: true, want: impersonation.ModeFull},
		{name: "full downgraded when policy disallows", mode: impersonation.ModeFull, allowFullMode: false, want: impersonation.ModeReadOnly},
		{name: "unknown mode rejected", mode: impersonation.Mode("super"), allowFullMode: true, wantErr: impersonation.ErrInvalidMode},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := impersonation.EffectiveMode(tc.mode, tc.allowFullMode)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("EffectiveMode(%q, %t) err=%v want=%v", tc.mode, tc.allowFullMode, err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("EffectiveMode(%q, %t) got=%q want=%q", tc.mode, tc.allowFullMode, got, tc.want)
			}
		})
	}
}

func TestNormalizePath(t *testing.T) {
	t.Parallel()

	valid := []struct {
		raw  string
		want string
	}{
		{raw: "", want: "/"},
		{raw: "/", want: "/"},
		{raw: "/api/v1/orders", want: "/api/v1/orders"},
		{raw: "api/v1/orders", want: "/api/v1/orders"},
		{raw: "//auth///password/", want: "/auth/password"},
		{raw: "/auth/./password", want: "/auth/password"},
		{raw: "/%61uth/password", want: "/auth/password"},
		{raw: "/api/v1/items/100%25", want: "/api/v1/items/100%"},
		{raw: "/api/v1/items/100%25off", want: "/api/v1/items/100%off"},
		{raw: "/api/v1/v1..v2/status", want: "/api/v1/v1..v2/status"},
	}

	for _, tc := range valid {
		tc := tc
		t.Run("valid_"+tc.raw, func(t *testing.T) {
			t.Parallel()
			got, err := impersonation.NormalizePath(tc.raw)
			if err != nil {
				t.Fatalf("NormalizePath(%q) unexpected error: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("NormalizePath(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}

	invalid := []string{
		"/api/../auth/password",
		"..",
		"/..",
		"/api/%2e%2e/auth/password",
		"/api/%2E%2E/auth/password",
		"/api/..%2fauth/password",
		"/api/%2e./auth/password",
		"/api/%252e%252e/auth/password",
		"/api/%252E%252E/auth/password",
		"/api/%25252e%25252e/auth/password",
		"/api/%252fauth/password",
		"/api/%252Fauth/password",
		"/api/%25252fauth/password",
		"/api/%255cauth/password",
		"/api/%255Cauth/password",
		"/api/%25255cauth/password",
		"/api/%2500/auth",
		"/api/%252500/auth",
		"/auth/%2570assword",
		"/auth/%250a/password",
		`/auth\password`,
		"/auth%5cpassword",
		"/auth%5Cpassword",
		"/auth\x00/password",
		"/auth%00/password",
		"/auth\r\n/password",
		"/auth%ZZ/password",
	}

	for _, raw := range invalid {
		raw := raw
		t.Run("invalid_"+raw, func(t *testing.T) {
			t.Parallel()
			got, err := impersonation.NormalizePath(raw)
			if !errors.Is(err, impersonation.ErrPathTraversal) {
				t.Fatalf("NormalizePath(%q) = (%q, %v), want ErrPathTraversal", raw, got, err)
			}
		})
	}
}

func TestEvaluateRequest(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	future := now.Add(15 * time.Minute)
	past := now.Add(-1 * time.Minute)

	defaultPolicy := impersonation.DefaultPolicy()
	fullPolicy := impersonation.DefaultPolicy()
	fullPolicy.AllowFullMode = true

	cases := []struct {
		name        string
		method      string
		rawPath     string
		session     impersonation.Session
		policy      impersonation.Policy
		now         time.Time
		wantAllowed bool
		wantErr     error
	}{
		{
			name:        "read_only allows GET",
			method:      "GET",
			rawPath:     "/api/v1/orders",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeReadOnly, ExpiresAt: future},
			policy:      defaultPolicy,
			now:         now,
			wantAllowed: true,
		},
		{
			name:        "empty mode defaults to read_only and allows lowercase head",
			method:      "head",
			rawPath:     "/api/v1/orders",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", ExpiresAt: future},
			policy:      defaultPolicy,
			now:         now,
			wantAllowed: true,
		},
		{
			name:        "read_only allows OPTIONS",
			method:      "OPTIONS",
			rawPath:     "/api/v1/orders",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeReadOnly, ExpiresAt: future},
			policy:      defaultPolicy,
			now:         now,
			wantAllowed: true,
		},
		{
			name:        "read_only blocks POST",
			method:      "POST",
			rawPath:     "/api/v1/orders",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeReadOnly, ExpiresAt: future},
			policy:      defaultPolicy,
			now:         now,
			wantAllowed: false,
			wantErr:     impersonation.ErrMutationBlocked,
		},
		{
			name:        "read_only blocks DELETE",
			method:      "DELETE",
			rawPath:     "/api/v1/orders/42",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeReadOnly, ExpiresAt: future},
			policy:      defaultPolicy,
			now:         now,
			wantAllowed: false,
			wantErr:     impersonation.ErrMutationBlocked,
		},
		{
			name:        "read_only blocks blank method",
			method:      "   ",
			rawPath:     "/api/v1/orders",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeReadOnly, ExpiresAt: future},
			policy:      defaultPolicy,
			now:         now,
			wantAllowed: false,
			wantErr:     impersonation.ErrMutationBlocked,
		},
		{
			name:        "ModeFull downgraded to read_only when policy disallows full mode",
			method:      "PATCH",
			rawPath:     "/api/v1/orders/42",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeFull, ExpiresAt: future},
			policy:      defaultPolicy,
			now:         now,
			wantAllowed: false,
			wantErr:     impersonation.ErrMutationBlocked,
		},
		{
			name:        "ModeFull downgraded allows GET",
			method:      "GET",
			rawPath:     "/api/v1/orders/42",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeFull, ExpiresAt: future},
			policy:      defaultPolicy,
			now:         now,
			wantAllowed: true,
		},
		{
			name:        "ModeFull allows POST when AllowFullMode is true",
			method:      "POST",
			rawPath:     "/api/v1/orders",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeFull, ExpiresAt: future},
			policy:      fullPolicy,
			now:         now,
			wantAllowed: true,
		},
		{
			name:        "blocked prefix denied even in ModeFull",
			method:      "GET",
			rawPath:     "/auth/password/reset",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeFull, ExpiresAt: future},
			policy:      fullPolicy,
			now:         now,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "blocked prefix exact match case-insensitive and percent-encoded",
			method:      "GET",
			rawPath:     "/%41UTH//MFA/",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeFull, ExpiresAt: future},
			policy:      fullPolicy,
			now:         now,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "blocked prefix respects segment boundaries",
			method:      "GET",
			rawPath:     "/auth/passwords",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeReadOnly, ExpiresAt: future},
			policy:      defaultPolicy,
			now:         now,
			wantAllowed: true,
		},
		{
			name:        "blocked prefix root blocks all paths",
			method:      "GET",
			rawPath:     "/api/v1/orders",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeFull},
			policy:      impersonation.Policy{AllowFullMode: true, BlockedPathPrefixes: []string{"  ", "/"}},
			now:         now,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "malformed blocked prefix fails closed",
			method:      "GET",
			rawPath:     "/api/v1/orders",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeFull},
			policy:      impersonation.Policy{AllowFullMode: true, BlockedPathPrefixes: []string{"/bad/../prefix"}},
			now:         now,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "traversal rejected before expiration check",
			method:      "GET",
			rawPath:     "/api/%2e%2e/auth/password",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeReadOnly, ExpiresAt: past},
			policy:      defaultPolicy,
			now:         now,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathTraversal,
		},
		{
			name:        "expired session rejected at exact ExpiresAt boundary",
			method:      "GET",
			rawPath:     "/api/v1/orders",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeReadOnly, ExpiresAt: now},
			policy:      defaultPolicy,
			now:         now,
			wantAllowed: false,
			wantErr:     impersonation.ErrSessionExpired,
		},
		{
			name:        "zero now falls back to wall clock and rejects past expiry",
			method:      "GET",
			rawPath:     "/api/v1/orders",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeReadOnly, ExpiresAt: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)},
			policy:      defaultPolicy,
			now:         time.Time{},
			wantAllowed: false,
			wantErr:     impersonation.ErrSessionExpired,
		},
		{
			name:        "unknown mode rejected",
			method:      "GET",
			rawPath:     "/api/v1/orders",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.Mode("elevated"), ExpiresAt: future},
			policy:      defaultPolicy,
			now:         now,
			wantAllowed: false,
			wantErr:     impersonation.ErrInvalidMode,
		},
		{
			name:        "empty AllowedReadMethods defaults to GET/HEAD/OPTIONS",
			method:      "GET",
			rawPath:     "/api/v1/orders",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeReadOnly},
			policy:      impersonation.Policy{},
			now:         now,
			wantAllowed: true,
		},
		{
			name:        "custom AllowedReadMethods restricts HEAD",
			method:      "HEAD",
			rawPath:     "/api/v1/orders",
			session:     impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeReadOnly},
			policy:      impersonation.Policy{AllowedReadMethods: []string{"GET"}},
			now:         now,
			wantAllowed: false,
			wantErr:     impersonation.ErrMutationBlocked,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dec := impersonation.EvaluateRequest(tc.method, tc.rawPath, tc.session, tc.policy, tc.now)
			if dec.Allowed != tc.wantAllowed {
				t.Fatalf("Allowed=%t want=%t (decision=%+v)", dec.Allowed, tc.wantAllowed, dec)
			}
			if !errors.Is(dec.Err, tc.wantErr) {
				t.Fatalf("Err=%v want=%v (decision=%+v)", dec.Err, tc.wantErr, dec)
			}
			if dec.Reason == "" {
				t.Fatalf("expected non-empty Reason in decision: %+v", dec)
			}
		})
	}
}

func ExampleEvaluateRequest() {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	session := impersonation.Session{
		SessionID: "imp-1",
		ActorID:   "operator-7",
		SubjectID: "user-42",
		Mode:      impersonation.ModeReadOnly,
		ExpiresAt: now.Add(15 * time.Minute),
	}
	policy := impersonation.DefaultPolicy()

	readDec := impersonation.EvaluateRequest("GET", "/api/v1/orders", session, policy, now)
	writeDec := impersonation.EvaluateRequest("POST", "/api/v1/orders", session, policy, now)
	blockedDec := impersonation.EvaluateRequest("GET", "/auth/password", session, policy, now)

	fmt.Println(readDec.Allowed, writeDec.Allowed, errors.Is(writeDec.Err, impersonation.ErrMutationBlocked), errors.Is(blockedDec.Err, impersonation.ErrPathBlocked))
	// Output:
	// true false true true
}

func ExampleNormalizePath() {
	cleaned, err := impersonation.NormalizePath("//api/v1/./orders/")
	fmt.Println(cleaned, err)
	// Output:
	// /api/v1/orders <nil>
}

func ExampleWithSession() {
	ctx := impersonation.WithSession(context.Background(), impersonation.Session{
		SessionID: "imp-2",
		ActorID:   "operator-7",
		SubjectID: "user-42",
		Mode:      impersonation.ModeReadOnly,
	})
	s, ok := impersonation.SessionFromContext(ctx)
	fmt.Println(ok, s.ActorID, s.SubjectID, s.Mode)
	// Output:
	// true operator-7 user-42 read_only
}

func TestEvaluateRequest_SuffixesMatcherAndReadOnlyPostPaths(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	readSess := impersonation.Session{
		SessionID: "s-ro",
		ActorID:   "a1",
		SubjectID: "u1",
		Mode:      impersonation.ModeReadOnly,
		ExpiresAt: now.Add(time.Hour),
	}
	fullSess := readSess
	fullSess.Mode = impersonation.ModeFull

	pol := impersonation.ResolvePolicy(impersonation.Policy{
		AllowFullMode:       true,
		BlockedPathSuffixes: []string{"  ", "/oauth/url", "tokens/revoke"},
		BlockedPathMatcher: func(p string) bool {
			return p == "/v1/custom/forbidden"
		},
		AllowedReadOnlyPostPaths: []string{
			" ",
			"/bad/../pattern",
			"/v1/preview",
			"/v1/threads/{id}/read",
			"/v1/threads/:id/media/sign-batch",
			"/v1/search/*/query",
			"/v1/providers/oauth/url", // denied by suffix even if listed here
		},
	})

	cases := []struct {
		name        string
		method      string
		path        string
		session     impersonation.Session
		policy      impersonation.Policy
		wantAllowed bool
		wantErr     error
	}{
		{
			name:        "suffix blocks nested oauth/url even in ModeFull",
			method:      "GET",
			path:        "/v1/integrations/provider/oauth/url",
			session:     fullSess,
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "suffix exact match case-insensitive",
			method:      "GET",
			path:        "/OAUTH/URL",
			session:     readSess,
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "suffix without leading slash still matches on segment boundary",
			method:      "GET",
			path:        "/v1/account/tokens/revoke",
			session:     readSess,
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "suffix respects segment boundary",
			method:      "GET",
			path:        "/v1/notoauth/url",
			session:     readSess,
			policy:      pol,
			wantAllowed: true,
		},
		{
			name:        "malformed suffix fails closed",
			method:      "GET",
			path:        "/v1/safe",
			session:     readSess,
			policy:      impersonation.Policy{BlockedPathSuffixes: []string{"/bad/../suffix"}},
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "root suffix fails closed",
			method:      "GET",
			path:        "/v1/safe",
			session:     readSess,
			policy:      impersonation.Policy{BlockedPathSuffixes: []string{"/"}},
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "BlockedPathMatcher blocks even in ModeFull",
			method:      "GET",
			path:        "/v1/custom/forbidden",
			session:     fullSess,
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "BlockedPathMatcher receives lowercased path preventing case bypass",
			method:      "GET",
			path:        "/V1/Custom/%46orbidden",
			session:     fullSess,
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "read-only POST allowed on exact allowlisted path",
			method:      "POST",
			path:        "/v1/preview",
			session:     readSess,
			policy:      pol,
			wantAllowed: true,
		},
		{
			name:        "read-only POST allowed on brace param path",
			method:      "POST",
			path:        "/v1/threads/thr_123/read",
			session:     readSess,
			policy:      pol,
			wantAllowed: true,
		},
		{
			name:        "read-only POST allowed on colon param path",
			method:      "POST",
			path:        "/v1/threads/thr_123/media/sign-batch",
			session:     readSess,
			policy:      pol,
			wantAllowed: true,
		},
		{
			name:        "read-only POST allowed on wildcard segment",
			method:      "POST",
			path:        "/v1/search/orders/query",
			session:     readSess,
			policy:      pol,
			wantAllowed: true,
		},
		{
			name:        "read-only POST denied when segment count differs",
			method:      "POST",
			path:        "/v1/threads/a/b/read",
			session:     readSess,
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrMutationBlocked,
		},
		{
			name:        "read-only POST denied when static segment mismatches",
			method:      "POST",
			path:        "/v1/threads/thr_123/delete",
			session:     readSess,
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrMutationBlocked,
		},
		{
			name:        "non-POST PUT denied even on allowlisted read-only POST path",
			method:      "PUT",
			path:        "/v1/preview",
			session:     readSess,
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrMutationBlocked,
		},
		{
			name:        "blocked suffix beats AllowedReadOnlyPostPaths",
			method:      "POST",
			path:        "/v1/providers/oauth/url",
			session:     readSess,
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := impersonation.EvaluateRequest(tc.method, tc.path, tc.session, tc.policy, now)
			if d.Allowed != tc.wantAllowed || !errors.Is(d.Err, tc.wantErr) {
				t.Fatalf("got allowed=%t err=%v, want allowed=%t err=%v", d.Allowed, d.Err, tc.wantAllowed, tc.wantErr)
			}
		})
	}
}

func TestEvaluateRequest_BlockedMethodPathMatcherAndPrefixScopedPostAllowlist(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	readSess := impersonation.Session{
		SessionID: "s-ro",
		ActorID:   "a1",
		SubjectID: "u1",
		Mode:      impersonation.ModeReadOnly,
		ExpiresAt: now.Add(time.Hour),
	}
	fullSess := readSess
	fullSess.Mode = impersonation.ModeFull

	pol := impersonation.ResolvePolicy(impersonation.Policy{
		AllowFullMode:       true,
		BlockedPathPrefixes: []string{"/api/v1/admin", "/api/v1/admin/impersonate"},
		BlockedMethodPathMatcher: func(method, p string) bool {
			if method == "DELETE" && (p == "/api/v1/users" || len(p) > len("/api/v1/users/") && p[:len("/api/v1/users/")] == "/api/v1/users/") {
				return true
			}
			return method == "POST" && p == "/api/v1/admin/impersonate/hard-blocked"
		},
		AllowedReadOnlyPostPaths: []string{
			"/api/v1/admin/impersonate/stop",
			"/api/v1/admin/impersonate/{id}/stop",
			"/api/v1/admin/impersonate/hard-blocked",
			"/api/v1/{section}/{resource}/query",
			"/*/*/search",
			"/api/v1/admin",
		},
	})

	cases := []struct {
		name        string
		method      string
		path        string
		session     impersonation.Session
		policy      impersonation.Policy
		wantAllowed bool
		wantErr     error
	}{
		{
			name:        "method_path_matcher_blocks_DELETE_even_in_full_mode",
			method:      "DELETE",
			path:        "/api/v1/users/42",
			session:     fullSess,
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "method_path_matcher_normalizes_case_and_percent_encoding",
			method:      "  delete  ",
			path:        "/API/V1/USERS/%34%32",
			session:     fullSess,
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "method_path_matcher_allows_GET_on_same_path",
			method:      "GET",
			path:        "/api/v1/users/42",
			session:     readSess,
			policy:      pol,
			wantAllowed: true,
		},
		{
			name:        "method_path_matcher_beats_AllowedReadOnlyPostPaths",
			method:      "POST",
			path:        "/api/v1/admin/impersonate/hard-blocked",
			session:     readSess,
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "allowlisted_stop_POST_under_blocked_prefix_allowed_in_read_only",
			method:      "POST",
			path:        "/api/v1/admin/impersonate/stop",
			session:     readSess,
			policy:      pol,
			wantAllowed: true,
		},
		{
			name:        "allowlisted_stop_POST_under_blocked_prefix_allowed_in_full_mode",
			method:      "POST",
			path:        "/api/v1/admin/impersonate/stop",
			session:     fullSess,
			policy:      pol,
			wantAllowed: true,
		},
		{
			name:        "allowlisted_param_POST_with_literal_blocked_prefix_allowed",
			method:      "POST",
			path:        "/api/v1/admin/impersonate/sess-99/stop",
			session:     readSess,
			policy:      pol,
			wantAllowed: true,
		},
		{
			name:        "wildcard_allowlisted_POST_cannot_bypass_blocked_prefix",
			method:      "POST",
			path:        "/api/v1/admin/secrets/query",
			session:     readSess,
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "wildcard_allowlisted_POST_cannot_bypass_blocked_prefix_in_full_mode",
			method:      "POST",
			path:        "/api/v1/admin/impersonate/query",
			session:     fullSess,
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "wildcard_star_POST_cannot_bypass_default_blocked_prefix",
			method:      "POST",
			path:        "/auth/password/search",
			session:     readSess,
			policy:      impersonation.ResolvePolicy(impersonation.Policy{AllowedReadOnlyPostPaths: []string{"/*/*/search"}}),
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "empty_allowlist_under_blocked_prefix_stays_blocked",
			method:      "POST",
			path:        "/api/v1/admin/impersonate/stop",
			session:     readSess,
			policy:      impersonation.Policy{BlockedPathPrefixes: []string{"/api/v1/admin"}},
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "malformed_allowlist_entry_skipped_before_literal_prefix_override",
			method:      "POST",
			path:        "/api/v1/admin/impersonate/stop",
			session:     readSess,
			policy:      impersonation.Policy{BlockedPathPrefixes: []string{"/api/v1/admin"}, AllowedReadOnlyPostPaths: []string{" ", "/bad/../pat", "/api/v1/admin/impersonate/stop"}},
			wantAllowed: true,
		},
		{
			name:        "GET_on_allowlisted_stop_path_under_blocked_prefix_stays_blocked",
			method:      "GET",
			path:        "/api/v1/admin/impersonate/stop",
			session:     readSess,
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "DELETE_on_allowlisted_stop_path_under_blocked_prefix_stays_blocked",
			method:      "DELETE",
			path:        "/api/v1/admin/impersonate/stop",
			session:     fullSess,
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "other_POST_under_blocked_prefix_stays_blocked",
			method:      "POST",
			path:        "/api/v1/admin/impersonate/start",
			session:     fullSess,
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "exact_blocked_prefix_not_overridden_by_AllowedReadOnlyPostPaths",
			method:      "POST",
			path:        "/api/v1/admin",
			session:     readSess,
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "malformed_blocked_prefix_fails_closed_even_on_allowlisted_POST",
			method:      "POST",
			path:        "/api/v1/admin/impersonate/stop",
			session:     readSess,
			policy:      impersonation.Policy{BlockedPathPrefixes: []string{"/api/v1/admin", "/bad/../prefix"}, AllowedReadOnlyPostPaths: []string{"/api/v1/admin/impersonate/stop"}},
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "root_blocked_prefix_fails_closed_even_on_allowlisted_POST",
			method:      "POST",
			path:        "/api/v1/admin/impersonate/stop",
			session:     readSess,
			policy:      impersonation.Policy{BlockedPathPrefixes: []string{"/"}, AllowedReadOnlyPostPaths: []string{"/api/v1/admin/impersonate/stop"}},
			wantAllowed: false,
			wantErr:     impersonation.ErrPathBlocked,
		},
		{
			name:        "expired_session_still_rejected_on_allowlisted_stop_POST",
			method:      "POST",
			path:        "/api/v1/admin/impersonate/stop",
			session:     impersonation.Session{SessionID: "s-exp", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeReadOnly, ExpiresAt: now.Add(-time.Second)},
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrSessionExpired,
		},
		{
			name:        "invalid_mode_still_rejected_on_allowlisted_stop_POST",
			method:      "POST",
			path:        "/api/v1/admin/impersonate/stop",
			session:     impersonation.Session{SessionID: "s-bad", ActorID: "a1", SubjectID: "u1", Mode: impersonation.Mode("bogus"), ExpiresAt: now.Add(time.Hour)},
			policy:      pol,
			wantAllowed: false,
			wantErr:     impersonation.ErrInvalidMode,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := impersonation.EvaluateRequest(tc.method, tc.path, tc.session, tc.policy, now)
			if d.Allowed != tc.wantAllowed || !errors.Is(d.Err, tc.wantErr) {
				t.Fatalf("got allowed=%t err=%v, want allowed=%t err=%v", d.Allowed, d.Err, tc.wantAllowed, tc.wantErr)
			}
		})
	}
}
