// SPDX-License-Identifier: MIT

package hmacauth_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/hmacauth"
)

// hostRequest builds a POST to host+target with the auth headers set and the
// signature computed by sign (which receives the finished request).
func hostRequest(host, target, ts, nonce string, hdr http.Header, body string, sign func(*http.Request) string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	req.Host = host
	for k, vs := range hdr {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set(hmacauth.DefaultTimestampHeader, ts)
	req.Header.Set(hmacauth.DefaultNonceHeader, nonce)
	req.Header.Set(hmacauth.DefaultSignatureHeader, sign(req))
	return req
}

func serve(h http.Handler, req *http.Request) int {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

// Regression: a signature made for one host must not be accepted by another
// service that shares the secret.
func TestMiddleware_HostIsSigned(t *testing.T) {
	t.Parallel()

	// The host is verified both in the default strict mode and when older
	// signature forms are allowed during a migration.
	for _, allowLegacy := range []bool{false, true} {
		h, now := newSignedHandler(t, hmacauth.Config{AllowLegacySignatures: allowLegacy})
		ts := strconv.FormatInt(now.Unix(), 10)
		body := `{"amount":5}`
		sign := func(r *http.Request) string {
			return hmacauth.SignHTTPRequest(qSecret, r, nil, ts, r.Header.Get(hmacauth.DefaultNonceHeader), []byte(body))
		}

		ok := hostRequest("payments.internal", "/transfer?to=alice", ts, "h1", nil, body, sign)
		if code := serve(h, ok); code != http.StatusOK {
			t.Fatalf("allowLegacy=%v: host-covering signature rejected on its own host: %d", allowLegacy, code)
		}

		// A request signed for payments.internal, sent to ledger.internal.
		replay := hostRequest("ledger.internal", "/transfer?to=alice", ts, "h2", nil, body, func(r *http.Request) string {
			c := r.Clone(r.Context())
			c.Host = "payments.internal"
			return hmacauth.SignHTTPRequest(qSecret, c, nil, ts, "h2", []byte(body))
		})
		if code := serve(h, replay); code != http.StatusUnauthorized {
			t.Fatalf("allowLegacy=%v: signature for payments.internal accepted on ledger.internal: %d", allowLegacy, code)
		}

		// Host matching is case-insensitive and ignores a trailing dot.
		mixed := hostRequest("Payments.Internal.", "/transfer?to=alice", ts, "h3", nil, body, func(r *http.Request) string {
			c := r.Clone(r.Context())
			c.Host = "payments.internal"
			return hmacauth.SignHTTPRequest(qSecret, c, nil, ts, "h3", []byte(body))
		})
		if code := serve(h, mixed); code != http.StatusOK {
			t.Fatalf("allowLegacy=%v: canonical host spelling rejected: %d", allowLegacy, code)
		}
	}
}

func TestMiddleware_EmptyHostFailsClosed(t *testing.T) {
	t.Parallel()

	h, now := newSignedHandler(t, hmacauth.Config{})
	ts := strconv.FormatInt(now.Unix(), 10)

	// HTTP/1.0-style request with empty Host or whitespace-only Host must fail closed with 401 INVALID_SIGNATURE.
	for i, badHost := range []string{"", "   ", "\t"} {
		nonce := "empty-host-" + strconv.Itoa(i)
		req := httptest.NewRequest(http.MethodPost, "/transfer", nil)
		req.Proto = "HTTP/1.0"
		req.ProtoMajor = 1
		req.ProtoMinor = 0
		req.Host = badHost
		req.Header.Set(hmacauth.DefaultTimestampHeader, ts)
		req.Header.Set(hmacauth.DefaultNonceHeader, nonce)
		// Even with a syntactically valid 64-hex signature, empty Host cannot verify.
		req.Header.Set(hmacauth.DefaultSignatureHeader, strings.Repeat("ab", 32))

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "INVALID_SIGNATURE") {
			t.Fatalf("host=%q: want 401 INVALID_SIGNATURE, got %d %s", badHost, rec.Code, rec.Body.String())
		}
	}
}

func TestMiddleware_OlderFormsRejectedUnlessAllowed(t *testing.T) {
	t.Parallel()

	legacy := func(cfg hmacauth.Config) (int, int) {
		h, now := newSignedHandler(t, cfg)
		ts := strconv.FormatInt(now.Unix(), 10)
		withQuery := hmacauth.SignRequestWithQuery(qSecret, http.MethodPost, "/sync", "a=1", ts, "l1", nil)
		pathOnly := hmacauth.SignRequest(qSecret, http.MethodPost, "/sync", ts, "l2", nil)
		return sendSigned(h, "/sync?a=1", ts, "l1", withQuery), sendSigned(h, "/sync", ts, "l2", pathOnly)
	}
	if q, p := legacy(hmacauth.Config{}); q != http.StatusUnauthorized || p != http.StatusUnauthorized {
		t.Fatalf("older forms must be rejected by default, got %d and %d", q, p)
	}
	if q, p := legacy(hmacauth.Config{AllowLegacySignatures: true}); q != http.StatusOK || p != http.StatusOK {
		t.Fatalf("older forms must work with AllowLegacySignatures, got %d and %d", q, p)
	}
	if q, p := legacy(hmacauth.Config{AllowLegacySignatures: true, RequireHostSignature: true}); q != http.StatusUnauthorized || p != http.StatusUnauthorized {
		t.Fatalf("deprecated RequireHostSignature must still override AllowLegacySignatures, got %d and %d", q, p)
	}
	if q, p := legacy(hmacauth.Config{AllowLegacySignatures: true, SignedHeaders: []string{"X-Tenant-ID"}}); q != http.StatusUnauthorized || p != http.StatusUnauthorized {
		t.Fatalf("SignedHeaders must reject older forms even with AllowLegacySignatures, got %d and %d", q, p)
	}
}

func TestMiddleware_SignedHeaders(t *testing.T) {
	t.Parallel()

	signed := []string{"X-Tenant-ID", "content-type", "x-tenant-id"}
	h, now := newSignedHandler(t, hmacauth.Config{SignedHeaders: signed})
	ts := strconv.FormatInt(now.Unix(), 10)
	hdr := http.Header{"X-Tenant-Id": {"acme"}, "Content-Type": {"application/json"}}
	signFor := func(nonce string, signedHdr http.Header) func(*http.Request) string {
		return func(r *http.Request) string {
			c := r.Clone(r.Context())
			c.Header = signedHdr.Clone()
			return hmacauth.SignHTTPRequest(qSecret, c, []string{"x-tenant-id", "Content-Type"}, ts, nonce, nil)
		}
	}

	if code := serve(h, hostRequest("api.internal", "/orders", ts, "s1", hdr, "", signFor("s1", hdr))); code != http.StatusOK {
		t.Fatalf("matching signed headers rejected: %d", code)
	}

	tampered := http.Header{"X-Tenant-Id": {"other-tenant"}, "Content-Type": {"application/json"}}
	if code := serve(h, hostRequest("api.internal", "/orders", ts, "s2", tampered, "", signFor("s2", hdr))); code != http.StatusUnauthorized {
		t.Fatalf("changed X-Tenant-ID accepted: %d", code)
	}

	// A signed header that was absent at signing cannot be added afterwards.
	noTenant := http.Header{"Content-Type": {"application/json"}}
	if code := serve(h, hostRequest("api.internal", "/orders", ts, "s3", hdr, "", signFor("s3", noTenant))); code != http.StatusUnauthorized {
		t.Fatalf("added signed header accepted: %d", code)
	}

	// An absent signed header must not collide with a present empty signed header.
	emptyTenant := http.Header{"X-Tenant-Id": {""}, "Content-Type": {"application/json"}}
	if code := serve(h, hostRequest("api.internal", "/orders", ts, "s3-empty", emptyTenant, "", signFor("s3-empty", noTenant))); code != http.StatusUnauthorized {
		t.Fatalf("present-empty header accepted for absent-header signature: %d", code)
	}
	if code := serve(h, hostRequest("api.internal", "/orders", ts, "s3-empty-ok", emptyTenant, "", signFor("s3-empty-ok", emptyTenant))); code != http.StatusOK {
		t.Fatalf("matching present-empty header rejected: %d", code)
	}

	// Repeated values are signed in order.
	multi := http.Header{"X-Tenant-Id": {" a ", "b"}, "Content-Type": {"application/json"}}
	if code := serve(h, hostRequest("api.internal", "/orders", ts, "s4", multi, "", signFor("s4", multi))); code != http.StatusOK {
		t.Fatalf("repeated header values rejected: %d", code)
	}
	swapped := http.Header{"X-Tenant-Id": {"b", "a"}, "Content-Type": {"application/json"}}
	if code := serve(h, hostRequest("api.internal", "/orders", ts, "s5", swapped, "", signFor("s5", multi))); code != http.StatusUnauthorized {
		t.Fatalf("reordered header values accepted: %d", code)
	}

	// Single comma-joined header value must not collide with split multi-value headers.
	commaJoined := http.Header{"X-Tenant-Id": {"a,b"}, "Content-Type": {"application/json"}}
	if code := serve(h, hostRequest("api.internal", "/orders", ts, "s5-split", commaJoined, "", signFor("s5-split", multi))); code != http.StatusUnauthorized {
		t.Fatalf("comma-joined header accepted for multi-value signature: %d", code)
	}

	// SignedHeaders always rejects the older forms.
	legacy := hmacauth.SignRequest(qSecret, http.MethodPost, "/orders", ts, "s6", nil)
	if code := sendSigned(h, "/orders", ts, "s6", legacy); code != http.StatusUnauthorized {
		t.Fatalf("path-only signature accepted with SignedHeaders set: %d", code)
	}
}

func TestCanonicalRequest_HeaderFramingInjectivity(t *testing.T) {
	t.Parallel()

	base := hmacauth.CanonicalRequest{
		Method:        http.MethodPost,
		Host:          "api.internal",
		Path:          "/orders",
		SignedHeaders: []string{"X-Scope", "X-Tenant-ID"},
		Timestamp:     "1700000000",
		Nonce:         "n-inj",
	}

	// Single comma value ("read,write") must never match split values ("read", "write").
	singleComma := base
	singleComma.Headers = http.Header{"X-Scope": {"read,write"}}
	splitMulti := base
	splitMulti.Headers = http.Header{"X-Scope": {"read", "write"}}

	sigSingle := hmacauth.SignCanonicalRequest(qSecret, singleComma)
	sigMulti := hmacauth.SignCanonicalRequest(qSecret, splitMulti)
	if sigSingle == "" || sigMulti == "" {
		t.Fatalf("expected non-empty signatures, got single=%q multi=%q", sigSingle, sigMulti)
	}
	if sigSingle == sigMulti {
		t.Fatalf("X-Scope: read,write collided with split X-Scope: read + X-Scope: write (%s)", sigSingle)
	}
	if hmacauth.VerifyCanonicalRequest(qSecret, splitMulti, sigSingle) {
		t.Fatal("single comma-value signature verified against split multi-value headers")
	}
	if hmacauth.VerifyCanonicalRequest(qSecret, singleComma, sigMulti) {
		t.Fatal("split multi-value signature verified against single comma-value header")
	}

	// Absent X-Tenant-ID must never match present-empty X-Tenant-ID: "".
	absent := base
	absent.Headers = http.Header{"X-Scope": {"read"}}
	presentEmpty := base
	presentEmpty.Headers = http.Header{"X-Scope": {"read"}, "X-Tenant-Id": {""}}
	presentOWS := base
	presentOWS.Headers = http.Header{"X-Scope": {"read"}, "X-Tenant-Id": {" \t "}}
	emptySlice := base
	emptySlice.Headers = http.Header{"X-Scope": {"read"}, "X-Tenant-Id": {}}

	sigAbsent := hmacauth.SignCanonicalRequest(qSecret, absent)
	sigPresentEmpty := hmacauth.SignCanonicalRequest(qSecret, presentEmpty)
	sigPresentOWS := hmacauth.SignCanonicalRequest(qSecret, presentOWS)
	sigEmptySlice := hmacauth.SignCanonicalRequest(qSecret, emptySlice)

	if sigAbsent == sigPresentEmpty {
		t.Fatalf("absent X-Tenant-ID collided with present-empty X-Tenant-ID (%s)", sigAbsent)
	}
	if hmacauth.VerifyCanonicalRequest(qSecret, presentEmpty, sigAbsent) {
		t.Fatal("absent-header signature verified against present-empty header")
	}
	if sigPresentEmpty != sigPresentOWS {
		t.Fatalf("OWS-only present header should match empty present header: %q != %q", sigPresentEmpty, sigPresentOWS)
	}
	if sigAbsent != sigEmptySlice {
		t.Fatalf("present key with zero-length slice should match absent count 0: %q != %q", sigAbsent, sigEmptySlice)
	}
}

func TestNewMiddleware_InvalidSignedHeaders(t *testing.T) {
	t.Parallel()

	for _, names := range [][]string{
		{""},
		{"   "},
		{"X Bad"},
		{"X-Ten\nant"},
		{"X-Tenant-ID\r\n"},
		{"\nX-Tenant-ID"},
		{"Host"},
		{"x-signature"},
		{hmacauth.DefaultTimestampHeader},
		{"X-Custom-Nonce"},
	} {
		_, err := hmacauth.NewMiddleware(hmacauth.Config{
			Secret:        qSecret,
			NonceHeader:   "X-Custom-Nonce",
			SignedHeaders: names,
		})
		if !errors.Is(err, hmacauth.ErrInvalidSignedHeader) {
			t.Fatalf("SignedHeaders %q: want ErrInvalidSignedHeader, got %v", names, err)
		}
	}
}

func TestCanonicalHost(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"API.Example.com":     "api.example.com",
		"api.example.com.":    "api.example.com",
		"api.example.com.:80": "api.example.com:80",
		"api.example.com:":    "api.example.com",
		"api.example.com.:":   "api.example.com",
		" Host:8443 ":         "host:8443",
		"\tHost:8443\t":       "host:8443",
		"[::1]":               "[::1]",
		"[::1]:":              "[::1]",
		"[::1]:8080":          "[::1]:8080",
		":":                   "",
		".":                   "",
		"":                    "",
		"   ":                 "",
	}
	for in, want := range cases {
		if got := hmacauth.CanonicalHost(in); got != want {
			t.Fatalf("CanonicalHost(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSignAndVerifyCanonicalRequest(t *testing.T) {
	t.Parallel()

	in := hmacauth.CanonicalRequest{
		Method:        "post",
		Host:          "API.internal",
		Path:          "/a%2Fb",
		RawQuery:      "z=1&a=2",
		Headers:       http.Header{"X-Tenant-Id": {"acme"}},
		SignedHeaders: []string{"X-Tenant-ID"},
		Timestamp:     "1700000000",
		Nonce:         "n",
		Body:          []byte("x"),
	}
	sig := hmacauth.SignCanonicalRequest(qSecret, in)
	if len(sig) != 64 {
		t.Fatalf("unexpected signature %q", sig)
	}
	if !hmacauth.VerifyCanonicalRequest(qSecret, in, " "+strings.ToUpper(sig)+" ") {
		t.Fatal("signature did not verify")
	}

	reordered := in
	reordered.Method = "POST"
	reordered.Host = "api.internal.:"
	reordered.RawQuery = "a=2&z=1"
	if !hmacauth.VerifyCanonicalRequest(qSecret, reordered, sig) {
		t.Fatal("equivalent canonical request did not verify")
	}

	// The host-covering form never collides with the older forms.
	old := hmacauth.SignRequestWithQuery(qSecret, in.Method, in.Path, in.RawQuery, in.Timestamp, in.Nonce, in.Body)
	if hmacauth.VerifyCanonicalRequest(qSecret, in, old) {
		t.Fatal("query-covering signature verified as host-covering")
	}

	for name, mutate := range map[string]func(*hmacauth.CanonicalRequest){
		"host":       func(c *hmacauth.CanonicalRequest) { c.Host = "other.internal" },
		"header":     func(c *hmacauth.CanonicalRequest) { c.Headers = http.Header{"X-Tenant-Id": {"other"}} },
		"signed set": func(c *hmacauth.CanonicalRequest) { c.SignedHeaders = nil },
		"body":       func(c *hmacauth.CanonicalRequest) { c.Body = []byte("y") },
		"path":       func(c *hmacauth.CanonicalRequest) { c.Path = "/a/b" },
	} {
		c := in
		mutate(&c)
		if hmacauth.VerifyCanonicalRequest(qSecret, c, sig) {
			t.Fatalf("changed %s still verified", name)
		}
	}

	for name, bad := range map[string]hmacauth.CanonicalRequest{
		"empty host":              {Method: "GET", Host: "", Path: "/"},
		"whitespace host":         {Method: "GET", Host: "   \t ", Path: "/"},
		"colon only host":         {Method: "GET", Host: ":", Path: "/"},
		"port only host":          {Method: "GET", Host: ":8080", Path: "/"},
		"dot only host":           {Method: "GET", Host: ".", Path: "/"},
		"slash in host":           {Method: "GET", Host: "api.internal/evil", Path: "/"},
		"query in host":           {Method: "GET", Host: "api.internal?a=1", Path: "/"},
		"fragment in host":        {Method: "GET", Host: "api.internal#x", Path: "/"},
		"userinfo in host":        {Method: "GET", Host: "user@api.internal", Path: "/"},
		"space in host":           {Method: "GET", Host: "api .internal", Path: "/"},
		"vtab in host":            {Method: "GET", Host: "\vapi.internal", Path: "/"},
		"leading lf in host":      {Method: "GET", Host: "\napi.internal", Path: "/"},
		"trailing cr in host":     {Method: "GET", Host: "api.internal\r", Path: "/"},
		"crlf in host":            {Method: "GET", Host: "a\r\nb", Path: "/"},
		"nul in host":             {Method: "GET", Host: "api.internal\x00", Path: "/"},
		"leading lf in method":    {Method: "\nGET", Host: "api.internal", Path: "/"},
		"trailing cr in method":   {Method: "GET\r", Host: "api.internal", Path: "/"},
		"control in header mid":   {Method: "GET", Host: "api.internal", Headers: http.Header{"X-A": {"a\nb"}}, SignedHeaders: []string{"X-A"}},
		"leading lf in header":    {Method: "GET", Host: "api.internal", Headers: http.Header{"X-A": {"\nval"}}, SignedHeaders: []string{"X-A"}},
		"trailing cr in header":   {Method: "GET", Host: "api.internal", Headers: http.Header{"X-A": {"val\r"}}, SignedHeaders: []string{"X-A"}},
		"crlf-only header value":  {Method: "GET", Host: "api.internal", Headers: http.Header{"X-A": {"\r\n"}}, SignedHeaders: []string{"X-A"}},
		"nul in header value":     {Method: "GET", Host: "api.internal", Headers: http.Header{"X-A": {"val\x00"}}, SignedHeaders: []string{"X-A"}},
		"bad header name":         {Method: "GET", Host: "api.internal", SignedHeaders: []string{"bad name"}},
		"trailing lf header name": {Method: "GET", Host: "api.internal", SignedHeaders: []string{"X-A\n"}},
	} {
		if got := hmacauth.SignCanonicalRequest(qSecret, bad); got != "" {
			t.Fatalf("%s: want empty signature, got %q", name, got)
		}
		if hmacauth.VerifyCanonicalRequest(qSecret, bad, sig) {
			t.Fatalf("%s: VerifyCanonicalRequest unexpectedly returned true", name)
		}
	}
	if hmacauth.SignCanonicalRequest("", in) != "" {
		t.Fatal("empty secret produced a signature")
	}
	for _, s := range []string{"", "zz", strings.Repeat("g", 64)} {
		if hmacauth.VerifyCanonicalRequest(qSecret, in, s) {
			t.Fatalf("malformed signature %q verified", s)
		}
	}
	if hmacauth.VerifyCanonicalRequest("", in, sig) {
		t.Fatal("empty secret verified")
	}
}

func TestSignHTTPRequest(t *testing.T) {
	t.Parallel()

	if hmacauth.SignHTTPRequest(qSecret, nil, nil, "1", "n", nil) != "" {
		t.Fatal("nil request produced a signature")
	}
	if hmacauth.SignHTTPRequest(qSecret, &http.Request{}, nil, "1", "n", nil) != "" {
		t.Fatal("request without URL produced a signature")
	}
	if hmacauth.SignHTTPRequest(qSecret, &http.Request{Method: http.MethodGet, URL: &url.URL{Path: "/"}}, nil, "1", "n", nil) != "" {
		t.Fatal("request with empty Host and URL.Host produced a signature")
	}
	if hmacauth.SignHTTPRequest(qSecret, &http.Request{Method: http.MethodGet, Host: "   ", URL: &url.URL{Host: "  ", Path: "/"}}, nil, "1", "n", nil) != "" {
		t.Fatal("request with whitespace-only Host and URL.Host produced a signature")
	}
	if hmacauth.SignHTTPRequest(qSecret, &http.Request{Method: http.MethodGet, Host: "\r\n", URL: &url.URL{Host: "api.internal", Path: "/"}}, nil, "1", "n", nil) != "" {
		t.Fatal("request with CRLF Host produced a signature instead of failing closed")
	}

	// A client request with empty or OWS-only Host falls back to URL.Host.
	u, _ := url.Parse("https://API.internal/x?b=2&a=1")
	client := &http.Request{Method: http.MethodGet, Host: "   ", URL: u, Header: http.Header{}}
	want := hmacauth.SignCanonicalRequest(qSecret, hmacauth.CanonicalRequest{
		Method: http.MethodGet, Host: "api.internal", Path: "/x", RawQuery: "a=1&b=2", Timestamp: "1", Nonce: "n",
	})
	if got := hmacauth.SignHTTPRequest(qSecret, client, nil, "1", "n", nil); got != want {
		t.Fatalf("SignHTTPRequest = %q, want %q", got, want)
	}

	// Empty URL path is normalized to "/" to match net/http wire format.
	rootURL, _ := url.Parse("https://API.internal")
	rootReq := &http.Request{Method: http.MethodGet, URL: rootURL, Header: http.Header{}}
	wantRoot := hmacauth.SignCanonicalRequest(qSecret, hmacauth.CanonicalRequest{
		Method: http.MethodGet, Host: "api.internal", Path: "/", Timestamp: "1", Nonce: "n",
	})
	if got := hmacauth.SignHTTPRequest(qSecret, rootReq, nil, "1", "n", nil); got != wantRoot {
		t.Fatalf("SignHTTPRequest empty path = %q, want %q", got, wantRoot)
	}
}

func TestSignHTTPRequest_EndToEndHTTPAndHTTPSWireParity(t *testing.T) {
	t.Parallel()

	signedHeaders := []string{"X-Tenant-ID", "X-Scope"}
	h, now := newSignedHandler(t, hmacauth.Config{SignedHeaders: signedHeaders})
	ts := strconv.FormatInt(now.Unix(), 10)

	cases := []struct {
		name  string
		tls   bool
		nonce string
	}{
		{name: "http_empty_path", tls: false, nonce: "e2e-http-root"},
		{name: "https_empty_path", tls: true, nonce: "e2e-https-root"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var srv *httptest.Server
			if tc.tls {
				srv = httptest.NewTLSServer(h)
			} else {
				srv = httptest.NewServer(h)
			}
			t.Cleanup(srv.Close)

			body := `{"sync":true}`
			// srv.URL has no trailing slash (r.URL.EscapedPath() == ""), exercising wire-format "/" parity.
			req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL, strings.NewReader(body))
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}
			req.Host = "" // force fallback to r.URL.Host, matching net/http client behavior
			req.Header.Set("X-Tenant-ID", "acme")
			req.Header.Add("X-Scope", "read")
			req.Header.Add("X-Scope", "write")
			req.Header.Set(hmacauth.DefaultTimestampHeader, ts)
			req.Header.Set(hmacauth.DefaultNonceHeader, tc.nonce)
			req.Header.Set(hmacauth.DefaultSignatureHeader, hmacauth.SignHTTPRequest(qSecret, req, signedHeaders, ts, tc.nonce, []byte(body)))

			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatalf("client.Do: %v", err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("expected 200 OK over real wire, got %d", resp.StatusCode)
			}
		})
	}
}
