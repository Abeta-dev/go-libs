// SPDX-License-Identifier: MIT

package oauthstate_test

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/oauthstate"
)

func TestRedactError(t *testing.T) {
	t.Parallel()

	if got := oauthstate.RedactError(""); got != "" {
		t.Fatalf("RedactError(\"\") = %q, want empty", got)
	}

	// Safe error strings must pass through untouched.
	safeInputs := []string{
		"invalid_grant: token has been expired or revoked",
		"HTTP 401 status code: 190",
		"grant_type=authorization_code&token_type=bearer&scope=openid+email",
		"https://idp.example.com/authorize?client_id=pub_123&response_type=code",
	}
	for _, in := range safeInputs {
		if got := oauthstate.RedactError(in); got != in {
			t.Fatalf("RedactError modified safe string:\n in: %q\ngot: %q", in, got)
		}
	}

	cases := []struct {
		name      string
		in        string
		forbidden []string
		wantSub   []string
	}{
		{
			name:      "query_and_form_secrets",
			in:        "POST https://idp.example.com/token?client_id=cid&client_secret=sec_val_1&code=auth_code_2&code_verifier=pkce_ver_3&access_token=at_4&refresh_token=rt_5&id_token=id_6&authorization=raw_7&api_key=ak_8",
			forbidden: []string{"sec_val_1", "auth_code_2", "pkce_ver_3", "at_4", "rt_5", "id_6", "raw_7", "ak_8"},
			wantSub:   []string{"client_id=cid", "client_secret=[REDACTED]", "code=[REDACTED]", "code_verifier=[REDACTED]", "access_token=[REDACTED]", "refresh_token=[REDACTED]", "id_token=[REDACTED]", "authorization=[REDACTED]", "api_key=[REDACTED]"},
		},
		{
			name:      "fragment_tokens_and_angle_brackets",
			in:        "redirect <https://app.example.com/cb#access_token=frag_at_1&id_token=frag_id_2&token_type=bearer>",
			forbidden: []string{"frag_at_1", "frag_id_2"},
			wantSub:   []string{"#access_token=[REDACTED]&id_token=[REDACTED]&token_type=bearer>"},
		},
		{
			name:      "quoted_query_and_json_secrets",
			in:        `{"access_token": "tok_json_1", "refresh_token": "rt_json_2", "id_token": "id_json_3", "client_secret": "s\"quoted\"4", "code": "code_5", "code_verifier": "ver_6", "authorization": "Bearer auth_7", "error": "invalid_grant"}`,
			forbidden: []string{"tok_json_1", "rt_json_2", "id_json_3", "quoted", "code_5", "ver_6", "auth_7"},
			wantSub:   []string{`"access_token": "[REDACTED]"`, `"client_secret": "[REDACTED]"`, `"authorization": "[REDACTED]"`, `"error": "invalid_grant"`},
		},
		{
			name:      "escaped_json_in_quoted_go_error",
			in:        `exchange failed: "{\"access_token\":\"esc_at_1\",\"refresh_token\":\"esc_rt_2\",\"client_secret\":\"esc_sec_3\",\"error\":\"invalid_grant\"}"`,
			forbidden: []string{"esc_at_1", "esc_rt_2", "esc_sec_3"},
			wantSub:   []string{`\"access_token\":\"[REDACTED]\"`, `\"refresh_token\":\"[REDACTED]\"`, `\"error\":\"invalid_grant\"`},
		},
		{
			name:      "authorization_headers_and_standalone_bearer",
			in:        `Authorization: Bearer jwt_tok_1; Authorization: Basic dXNlcjpwYXNz; map[Authorization:[Bearer hdr_tok_2]]; invalid bearer standalone_tok_3`,
			forbidden: []string{"jwt_tok_1", "dXNlcjpwYXNz", "hdr_tok_2", "standalone_tok_3"},
			wantSub:   []string{"Authorization: [REDACTED];", "map[Authorization: [REDACTED]];", "Bearer [REDACTED]"},
		},
		{
			name:      "colon_delimited_and_quoted_kv_secrets",
			in:        `client_secret: col_sec_1, access_token: "col at 2", code_verifier= "kv ver 3", token=tok_4, password=pw_5`,
			forbidden: []string{"col_sec_1", "col at 2", "kv ver 3", "tok_4", "pw_5"},
			wantSub:   []string{"client_secret: [REDACTED]", "access_token: [REDACTED]", "token=[REDACTED]", "password=[REDACTED]"},
		},
		{
			name:      "url_embedded_userinfo_credentials",
			in:        "dial https://cid_user:super_secret_pw@idp.example.com/token and https://ghp_single_secret@api.github.com/user?email=alice@example.com failed",
			forbidden: []string{"cid_user", "super_secret_pw", "ghp_single_secret"},
			wantSub:   []string{"https://[REDACTED]@idp.example.com/token", "https://[REDACTED]@api.github.com/user?email=alice@example.com"},
		},
		{
			name:      "query_authorization_scheme_and_percent_encoded_secrets",
			in:        "GET https://idp.example.com/cb?authorization=Bearer eyJ_leaked_1&x=1; authorization=Basic dXNlcjpwYXNz; authorization=DPoP dpop_q_1; redirect_uri=https%3A%2F%2Fapp.example.com%2Fcb%3Fcode%3Denc_code_1%26client_secret%3Denc_sec_2%26state%3Dok",
			forbidden: []string{"eyJ_leaked_1", "dXNlcjpwYXNz", "dpop_q_1", "enc_code_1", "enc_sec_2"},
			wantSub:   []string{"authorization=[REDACTED]&x=1", "authorization=[REDACTED];", "code%3D[REDACTED]%26client_secret%3D[REDACTED]%26state%3Dok"},
		},
		{
			name:      "dpop_headers_json_password_and_escaped_quotes",
			in:        `Authorization: DPoP dpop_hdr_1; DPoP dpop_bare_2; {"secret":"j_sec_1","password":"j_pw_2"}; "{\"client_secret\":\"s\\\"quoted\\\"4\",\"password\":\"esc_pw_5\",\"error\":\"invalid_grant\"}"; api_key: ak_col_1, password: pw_col_2, secret: sec_col_3`,
			forbidden: []string{"dpop_hdr_1", "dpop_bare_2", "j_sec_1", "j_pw_2", "quoted", "esc_pw_5", "ak_col_1", "pw_col_2", "sec_col_3"},
			wantSub:   []string{"Authorization: [REDACTED];", "DPoP [REDACTED];", `"secret":"[REDACTED]"`, `"password":"[REDACTED]"`, `\"client_secret\":\"[REDACTED]\"`, `\"password\":\"[REDACTED]\"`, `\"error\":\"invalid_grant\"`, "api_key: [REDACTED]", "password: [REDACTED]", "secret: [REDACTED]"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := oauthstate.RedactError(tc.in)
			for _, f := range tc.forbidden {
				if strings.Contains(got, f) {
					t.Fatalf("RedactError leaked %q in %q", f, got)
				}
			}
			for _, sub := range tc.wantSub {
				if !strings.Contains(got, sub) {
					t.Fatalf("RedactError missing %q in %q", sub, got)
				}
			}
			// Idempotency invariant.
			if again := oauthstate.RedactError(got); again != got {
				t.Fatalf("RedactError is not idempotent:\nfirst:  %q\nsecond: %q", got, again)
			}
		})
	}
}

func TestBuildSafeCallbackRedirect_Valid(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		origin string
		path   string
		params url.Values
		want   string
	}{
		{
			name:   "https_with_params",
			origin: "https://app.example.com",
			path:   "/oauth/callback",
			params: url.Values{"state": {"st_1"}, "code": {"c 2"}},
			want:   "https://app.example.com/oauth/callback?code=c+2&state=st_1",
		},
		{
			name:   "https_trailing_slash_uppercase_and_port",
			origin: "  HTTPS://App.Example.COM:8443/  ",
			path:   "/auth/done",
			params: nil,
			want:   "https://app.example.com:8443/auth/done",
		},
		{
			name:   "https_root_path_and_empty_param_slice",
			origin: "https://app.example.com",
			path:   "/",
			params: url.Values{"ignored": {}},
			want:   "https://app.example.com/",
		},
		{
			name:   "http_localhost_with_port",
			origin: "http://LOCALHOST:3000",
			path:   "/oauth/callback",
			params: url.Values{"ok": {"1"}, "err": {"bad\r\nSet-Cookie: a=1"}},
			want:   "http://localhost:3000/oauth/callback?err=bad%0D%0ASet-Cookie%3A+a%3D1&ok=1",
		},
		{
			name:   "http_127_0_0_1_with_port",
			origin: "http://127.0.0.1:5173",
			path:   "/settings/connect",
			params: nil,
			want:   "http://127.0.0.1:5173/settings/connect",
		},
		{
			name:   "https_ipv6_with_and_without_port",
			origin: "https://[2001:DB8::1]:8443",
			path:   "/oauth/v1:done",
			params: nil,
			want:   "https://[2001:db8::1]:8443/oauth/v1:done",
		},
		{
			name:   "https_ipv6_without_port_and_safe_percent_path",
			origin: "https://[::1]",
			path:   "/oauth/callback%21",
			params: nil,
			want:   "https://[::1]/oauth/callback%21",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := oauthstate.BuildSafeCallbackRedirect(tc.origin, tc.path, tc.params)
			if err != nil {
				t.Fatalf("BuildSafeCallbackRedirect(%q, %q) unexpected err: %v", tc.origin, tc.path, err)
			}
			if got != tc.want {
				t.Fatalf("BuildSafeCallbackRedirect = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBuildSafeCallbackRedirect_RejectsUnsafeInputs(t *testing.T) {
	t.Parallel()

	badOrigins := []string{
		"",
		"   ",
		"https://app.example.com\r\nSet-Cookie: a=1",
		"https://app.example.com\x00",
		"https://app.example.com\\evil",
		"https://app.example.com\u202e",
		"https://app.example.com extra",
		"https://app.example.com?q=1",
		"https://app.example.com#frag",
		"://missing-scheme",
		"https:app.example.com",
		"ftp://app.example.com",
		"javascript:alert(1)",
		"http://app.example.com",
		"http://localhost.evil.com",
		"http://127.0.0.1.evil.com",
		"http://127.0.0.2:3000",
		"http://[::1]:3000",
		"https://user:pass@app.example.com",
		"https://app.example.com@evil.com",
		"https:///only-path",
		"https://app.example.com/subpath",
		"https://app.example.com:",
		"https://[::1%25eth0]:8443",
		"https://[]",
		"https://:443",
		"https://[not-an-ip]",
		"https://[127.0.0.1]",
		"https://[::1::2]",
		"https://[1:2:3:4:5:6:7:8:9]",
		"https://.example.com",
		"https://example.com.",
		"https://a..b.com",
		"https://bad_host!.example.com",
		"https://app.example.com:0",
		"https://app.example.com:080",
		"https://app.example.com:65536",
		"https://app.example.com:123456",
		"https://app.example.com:abc",
		"https://-leading.example.com",
		"https://trailing-.example.com",
		"https://" + strings.Repeat("a", 64) + ".example.com",
		"https://" + strings.Repeat("a.", 127) + "com",
		"https://app.example.com\u200b",
		"https://app.example.com\ufeff",
		"https://app.example.com\xff",
	}

	for _, origin := range badOrigins {
		if got, err := oauthstate.BuildSafeCallbackRedirect(origin, "/cb", nil); !errors.Is(err, oauthstate.ErrInvalidCallbackURL) || got != "" {
			t.Fatalf("unsafe origin %q = (%q, %v), want (\"\", ErrInvalidCallbackURL)", origin, got, err)
		}
	}

	// Defense-in-depth unit checks for internal origin host and port validators.
	for _, badBracketed := range []string{"not-an-ip", "127.0.0.1", "fe80::1%eth0"} {
		if _, ok := oauthstate.NormalizeOriginHostForTest(badBracketed, true); ok {
			t.Fatalf("NormalizeOriginHostForTest(%q, true) = ok, want false", badBracketed)
		}
	}
	if oauthstate.IsValidPortForTest("44a") {
		t.Fatal("IsValidPortForTest(\"44a\") = true, want false")
	}

	badPaths := []string{
		"",
		" ",
		"cb",
		"https://evil.com/cb",
		"javascript:alert(1)",
		"/javascript:alert(1)",
		"/https:evil.com",
		"//evil.com/cb",
		"/a//b",
		`/\evil.com`,
		`\/evil.com`,
		"/cb\r\nLocation: https://evil.com",
		"/cb\x00",
		"/cb with space",
		"/cb\u202e",
		"/cb?redirect=https://evil.com",
		"/cb#frag",
		"/.",
		"/..",
		"/app/../admin",
		"/app/./cb",
		"/%2f/evil.com",
		"/%2F/evil.com",
		"/%5cevil.com",
		"/%5Cevil.com",
		"/%252f/evil.com",
		"/%2e%2e/admin",
		"/%00",
		"/%0d%0aX:y",
		"/%ZZ",
		"/%c0%af",
		"/cb\xff",
		"/cb\u200b",
		"/cb\ufeff",
	}

	for _, p := range badPaths {
		if got, err := oauthstate.BuildSafeCallbackRedirect("https://app.example.com", p, nil); !errors.Is(err, oauthstate.ErrInvalidCallbackURL) || got != "" {
			t.Fatalf("unsafe path %q = (%q, %v), want (\"\", ErrInvalidCallbackURL)", p, got, err)
		}
	}
}

func ExampleRedactError() {
	raw := "POST https://idp.example.com/token?client_secret=s3cr3t&code=abc123 failed: Authorization: Bearer eyJtok"
	fmt.Println(oauthstate.RedactError(raw))
	// Output:
	// POST https://idp.example.com/token?client_secret=[REDACTED]&code=[REDACTED] failed: Authorization: [REDACTED]
}

func ExampleBuildSafeCallbackRedirect() {
	redirect, _ := oauthstate.BuildSafeCallbackRedirect(
		"https://app.example.com",
		"/oauth/callback",
		url.Values{"status": {"connected"}},
	)
	fmt.Println(redirect)
	// Output:
	// https://app.example.com/oauth/callback?status=connected
}
