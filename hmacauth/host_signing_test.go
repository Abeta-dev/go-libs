// SPDX-License-Identifier: MIT

package hmacauth_test

import (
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

	for _, required := range []bool{false, true} {
		h, now := newSignedHandler(t, hmacauth.Config{RequireHostSignature: required})
		ts := strconv.FormatInt(now.Unix(), 10)
		body := `{"amount":5}`
		sign := func(r *http.Request) string {
			return hmacauth.SignHTTPRequest(qSecret, r, nil, ts, r.Header.Get(hmacauth.DefaultNonceHeader), []byte(body))
		}

		ok := hostRequest("payments.internal", "/transfer?to=alice", ts, "h1", nil, body, sign)
		if code := serve(h, ok); code != http.StatusOK {
			t.Fatalf("required=%v: host-covering signature rejected on its own host: %d", required, code)
		}

		// A request signed for payments.internal, sent to ledger.internal.
		replay := hostRequest("ledger.internal", "/transfer?to=alice", ts, "h2", nil, body, func(r *http.Request) string {
			c := r.Clone(r.Context())
			c.Host = "payments.internal"
			return hmacauth.SignHTTPRequest(qSecret, c, nil, ts, "h2", []byte(body))
		})
		if code := serve(h, replay); code != http.StatusUnauthorized {
			t.Fatalf("required=%v: signature for payments.internal accepted on ledger.internal: %d", required, code)
		}

		// Host matching is case-insensitive and ignores a trailing dot.
		mixed := hostRequest("Payments.Internal.", "/transfer?to=alice", ts, "h3", nil, body, func(r *http.Request) string {
			c := r.Clone(r.Context())
			c.Host = "payments.internal"
			return hmacauth.SignHTTPRequest(qSecret, c, nil, ts, "h3", []byte(body))
		})
		if code := serve(h, mixed); code != http.StatusOK {
			t.Fatalf("required=%v: canonical host spelling rejected: %d", required, code)
		}
	}
}

func TestMiddleware_RequireHostSignatureRejectsOlderForms(t *testing.T) {
	t.Parallel()

	legacy := func(required bool) (int, int) {
		h, now := newSignedHandler(t, hmacauth.Config{RequireHostSignature: required})
		ts := strconv.FormatInt(now.Unix(), 10)
		withQuery := hmacauth.SignRequestWithQuery(qSecret, http.MethodPost, "/sync", "a=1", ts, "l1", nil)
		pathOnly := hmacauth.SignRequest(qSecret, http.MethodPost, "/sync", ts, "l2", nil)
		return sendSigned(h, "/sync?a=1", ts, "l1", withQuery), sendSigned(h, "/sync", ts, "l2", pathOnly)
	}
	if q, p := legacy(false); q != http.StatusOK || p != http.StatusOK {
		t.Fatalf("older forms must keep working by default, got %d and %d", q, p)
	}
	if q, p := legacy(true); q != http.StatusUnauthorized || p != http.StatusUnauthorized {
		t.Fatalf("older forms must be rejected when host signing is required, got %d and %d", q, p)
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

	// Repeated values are signed in order.
	multi := http.Header{"X-Tenant-Id": {" a ", "b"}, "Content-Type": {"application/json"}}
	if code := serve(h, hostRequest("api.internal", "/orders", ts, "s4", multi, "", signFor("s4", multi))); code != http.StatusOK {
		t.Fatalf("repeated header values rejected: %d", code)
	}
	swapped := http.Header{"X-Tenant-Id": {"b", "a"}, "Content-Type": {"application/json"}}
	if code := serve(h, hostRequest("api.internal", "/orders", ts, "s5", swapped, "", signFor("s5", multi))); code != http.StatusUnauthorized {
		t.Fatalf("reordered header values accepted: %d", code)
	}

	// SignedHeaders implies RequireHostSignature: older forms are rejected.
	legacy := hmacauth.SignRequest(qSecret, http.MethodPost, "/orders", ts, "s6", nil)
	if code := sendSigned(h, "/orders", ts, "s6", legacy); code != http.StatusUnauthorized {
		t.Fatalf("path-only signature accepted with SignedHeaders set: %d", code)
	}
}

func TestNewMiddleware_InvalidSignedHeaders(t *testing.T) {
	t.Parallel()

	for _, names := range [][]string{
		{""},
		{"X Bad"},
		{"X-Ten\nant"},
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
		" Host:8443 ":         "host:8443",
		"[::1]":               "[::1]",
		"[::1]:8080":          "[::1]:8080",
		"":                    "",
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
	reordered.Host = "api.internal."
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
		"control in header": {Headers: http.Header{"X-A": {"a\nb"}}, SignedHeaders: []string{"X-A"}},
		"control in host":   {Host: "a\r\nb"},
		"bad header name":   {SignedHeaders: []string{"bad name"}},
	} {
		if got := hmacauth.SignCanonicalRequest(qSecret, bad); got != "" {
			t.Fatalf("%s: want empty signature, got %q", name, got)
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

	// A client request has an empty Host; the URL host is what net/http sends.
	u, _ := url.Parse("https://API.internal/x?b=2&a=1")
	client := &http.Request{Method: http.MethodGet, URL: u, Header: http.Header{}}
	want := hmacauth.SignCanonicalRequest(qSecret, hmacauth.CanonicalRequest{
		Method: http.MethodGet, Host: "api.internal", Path: "/x", RawQuery: "a=1&b=2", Timestamp: "1", Nonce: "n",
	})
	if got := hmacauth.SignHTTPRequest(qSecret, client, nil, "1", "n", nil); got != want {
		t.Fatalf("SignHTTPRequest = %q, want %q", got, want)
	}
}
