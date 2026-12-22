// SPDX-License-Identifier: MIT

package runtimesettings_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/runtimesettings"
)

func TestHTTPHandler_LifecycleAndSecurity(t *testing.T) {
	t.Parallel()

	src := runtimesettings.NewWritableMapSource(nil)
	store, err := runtimesettings.New(src, runtimesettings.WithTTL(time.Hour))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	reg, err := runtimesettings.NewRegistry(store, src, sampleDefinitions())
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	handler := runtimesettings.NewHTTPHandler(
		reg,
		nil,
		runtimesettings.WithMaxBodyBytes(0),
		runtimesettings.WithMaxBodyBytes(256),
		runtimesettings.WithActorFunc(func(r *http.Request) string {
			return r.Header.Get("X-Admin-ID")
		}),
	)

	// 1. GET / lists all settings deterministically with secrets masked.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if nosniff := rec.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q", nosniff)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	if strings.Contains(rec.Body.String(), "default-secret-val") {
		t.Fatalf("GET / leaked secret default in JSON body: %s", rec.Body.String())
	}
	var listResp struct {
		Settings []runtimesettings.Entry `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal GET /: %v", err)
	}
	if len(listResp.Settings) != len(sampleDefinitions()) {
		t.Fatalf("len(settings) = %d, want %d", len(listResp.Settings), len(sampleDefinitions()))
	}

	// 2. Empty path (e.g. via http.StripPrefix) also serves GET /.
	recEmpty := httptest.NewRecorder()
	reqEmpty := httptest.NewRequest(http.MethodGet, "/admin/settings", nil)
	http.StripPrefix("/admin/settings", handler).ServeHTTP(recEmpty, reqEmpty)
	if recEmpty.Code != http.StatusOK {
		t.Fatalf("StripPrefix GET status = %d", recEmpty.Code)
	}

	// 3. PUT /{key} updates setting, passes actor, refreshes store, returns Entry.
	recPut := httptest.NewRecorder()
	reqPut := httptest.NewRequest(http.MethodPut, "/worker.concurrency", strings.NewReader(`{"value":"128"}`))
	reqPut.Header.Set("Content-Type", "application/json; charset=utf-8")
	reqPut.Header.Set("X-Admin-ID", "adm_99")
	handler.ServeHTTP(recPut, reqPut)
	if recPut.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, body = %s", recPut.Code, recPut.Body.String())
	}
	var putEntry runtimesettings.Entry
	if err := json.Unmarshal(recPut.Body.Bytes(), &putEntry); err != nil {
		t.Fatalf("unmarshal PUT: %v", err)
	}
	if putEntry.Value != "128" || !putEntry.Overridden {
		t.Fatalf("PUT entry = %+v", putEntry)
	}
	if src.UpdatedBy("worker.concurrency") != "adm_99" {
		t.Fatalf("actor = %q, want adm_99", src.UpdatedBy("worker.concurrency"))
	}
	if got := store.Int("worker.concurrency", 16, 1, 256); got != 128 {
		t.Fatalf("Store.Int after PUT = %d, want 128", got)
	}

	// 4. PATCH /{key} updates enum setting and GET /{key} reads it back.
	recPatch := httptest.NewRecorder()
	reqPatch := httptest.NewRequest(http.MethodPatch, "/stream.transport", strings.NewReader(`{"value":"poll"}`))
	handler.ServeHTTP(recPatch, reqPatch)
	if recPatch.Code != http.StatusOK {
		t.Fatalf("PATCH status = %d, body = %s", recPatch.Code, recPatch.Body.String())
	}
	recGet := httptest.NewRecorder()
	handler.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/stream.transport", nil))
	if recGet.Code != http.StatusOK {
		t.Fatalf("GET /{key} status = %d", recGet.Code)
	}
	var getEntry runtimesettings.Entry
	if err := json.Unmarshal(recGet.Body.Bytes(), &getEntry); err != nil {
		t.Fatalf("unmarshal GET /{key}: %v", err)
	}
	if getEntry.Value != "poll" || !getEntry.Overridden {
		t.Fatalf("GET /{key} entry = %+v", getEntry)
	}

	// 5. PUT /{secret_key} masks secret value in HTTP response while updating Store.
	recSec := httptest.NewRecorder()
	handler.ServeHTTP(recSec, httptest.NewRequest(http.MethodPut, "/webhook.signing_secret", strings.NewReader(`{"value":"top-secret-token"}`)))
	if recSec.Code != http.StatusOK {
		t.Fatalf("PUT secret status = %d", recSec.Code)
	}
	if strings.Contains(recSec.Body.String(), "top-secret-token") {
		t.Fatalf("PUT secret echoed raw secret: %s", recSec.Body.String())
	}
	if got := store.String("webhook.signing_secret", ""); got != "top-secret-token" {
		t.Fatalf("Store.String(secret) = %q, want top-secret-token", got)
	}

	// 6. DELETE /{key} resets setting back to default.
	recDel := httptest.NewRecorder()
	handler.ServeHTTP(recDel, httptest.NewRequest(http.MethodDelete, "/worker.concurrency", nil))
	if recDel.Code != http.StatusOK {
		t.Fatalf("DELETE status = %d, body = %s", recDel.Code, recDel.Body.String())
	}
	var delEntry runtimesettings.Entry
	if err := json.Unmarshal(recDel.Body.Bytes(), &delEntry); err != nil {
		t.Fatalf("unmarshal DELETE: %v", err)
	}
	if delEntry.Value != "16" || delEntry.Overridden {
		t.Fatalf("DELETE entry = %+v", delEntry)
	}
	if got := store.Int("worker.concurrency", 16, 1, 256); got != 16 {
		t.Fatalf("Store.Int after DELETE = %d, want 16", got)
	}
}

func TestHTTPHandler_ErrorsAndEdgeCases(t *testing.T) {
	t.Parallel()

	// Nil and zero-value registries fail closed with 503.
	for _, uninit := range []*runtimesettings.Registry{nil, {}} {
		nilHandler := runtimesettings.NewHTTPHandler(uninit)
		recNil := httptest.NewRecorder()
		nilHandler.ServeHTTP(recNil, httptest.NewRequest(http.MethodGet, "/", nil))
		if recNil.Code != http.StatusServiceUnavailable {
			t.Fatalf("uninitialized registry status = %d, want 503", recNil.Code)
		}
	}

	src := runtimesettings.NewWritableMapSource(nil)
	store, err := runtimesettings.New(src)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	reg, err := runtimesettings.NewRegistry(store, src, sampleDefinitions())
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	handler := runtimesettings.NewHTTPHandler(reg, runtimesettings.WithMaxBodyBytes(64))

	cases := []struct {
		name        string
		method      string
		target      string
		rawPath     string
		contentType string
		body        string
		nilBody     bool
		wantStatus  int
	}{
		{"POST root disallowed", http.MethodPost, "/", "", "", "", false, http.StatusMethodNotAllowed},
		{"POST key disallowed", http.MethodPost, "/worker.concurrency", "", "", `{"value":"10"}`, false, http.StatusMethodNotAllowed},
		{"nested slash path", http.MethodGet, "/a/b", "", "", "", false, http.StatusNotFound},
		{"dotdot path", http.MethodGet, "/..", "", "", "", false, http.StatusNotFound},
		{"backslash path", http.MethodGet, `/a\b`, "", "", "", false, http.StatusNotFound},
		{"encoded slash RawPath", http.MethodGet, "/worker.concurrency", "/worker%2Fconcurrency", "", "", false, http.StatusNotFound},
		{"encoded backslash RawPath", http.MethodGet, "/worker.concurrency", "/worker%5Cconcurrency", "", "", false, http.StatusNotFound},
		{"encoded nul RawPath", http.MethodGet, "/worker.concurrency", "/worker%00concurrency", "", "", false, http.StatusNotFound},
		{"double-encoded percent RawPath", http.MethodGet, "/worker.concurrency", "/worker%252Fconcurrency", "", "", false, http.StatusNotFound},
		{"truncated percent RawPath", http.MethodGet, "/worker.concurrency", "/worker%", "", "", false, http.StatusNotFound},
		{"benign encoded RawPath", http.MethodGet, "/worker.concurrency", "/worker%2Econcurrency", "", "", false, http.StatusOK},
		{"GET unknown key", http.MethodGet, "/does.not.exist", "", "", "", false, http.StatusNotFound},
		{"PUT unknown key", http.MethodPut, "/does.not.exist", "", "", `{"value":"10"}`, false, http.StatusNotFound},
		{"DELETE unknown key", http.MethodDelete, "/does.not.exist", "", "", "", false, http.StatusNotFound},
		{"PUT text/plain content type", http.MethodPut, "/worker.concurrency", "", "text/plain", `{"value":"10"}`, false, http.StatusUnsupportedMediaType},
		{"PUT form content type", http.MethodPut, "/worker.concurrency", "", "application/x-www-form-urlencoded", `{"value":"10"}`, false, http.StatusUnsupportedMediaType},
		{"PUT malformed content type", http.MethodPut, "/worker.concurrency", "", "application/json; ;=", `{"value":"10"}`, false, http.StatusUnsupportedMediaType},
		{"PUT nil body", http.MethodPut, "/worker.concurrency", "", "", "", true, http.StatusBadRequest},
		{"PUT empty body", http.MethodPut, "/worker.concurrency", "", "", "", false, http.StatusBadRequest},
		{"PUT whitespace body", http.MethodPut, "/worker.concurrency", "", "", "   ", false, http.StatusBadRequest},
		{"PUT invalid json", http.MethodPut, "/worker.concurrency", "", "", "{bad", false, http.StatusBadRequest},
		{"PUT unknown field", http.MethodPut, "/worker.concurrency", "", "", `{"value":"10","extra":true}`, false, http.StatusBadRequest},
		{"PUT missing value", http.MethodPut, "/worker.concurrency", "", "", `{}`, false, http.StatusBadRequest},
		{"PUT null value", http.MethodPut, "/worker.concurrency", "", "", `{"value":null}`, false, http.StatusBadRequest},
		{"PUT trailing json", http.MethodPut, "/worker.concurrency", "", "", `{"value":"10"}{"value":"20"}`, false, http.StatusBadRequest},
		{"PUT trailing garbage", http.MethodPut, "/worker.concurrency", "", "", `{"value":"10"} x`, false, http.StatusBadRequest},
		{"PUT invalid schema value", http.MethodPut, "/worker.concurrency", "", "", `{"value":"9999"}`, false, http.StatusBadRequest},
		{"PUT body too large", http.MethodPut, "/app.region", "", "", `{"value":"` + strings.Repeat("a", 80) + `"}`, false, http.StatusRequestEntityTooLarge},
		{"PUT trailing space too large", http.MethodPut, "/app.region", "", "", `{"value":"ok"}` + strings.Repeat(" ", 80), false, http.StatusRequestEntityTooLarge},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var req *http.Request
			if tc.nilBody {
				req = httptest.NewRequest(tc.method, tc.target, nil)
				req.Body = nil
			} else if tc.body == "" && tc.method == http.MethodPut && tc.name == "PUT empty body" {
				req = httptest.NewRequest(tc.method, tc.target, bytes.NewReader(nil))
			} else {
				req = httptest.NewRequest(tc.method, tc.target, strings.NewReader(tc.body))
			}
			if tc.rawPath != "" {
				req.URL.RawPath = tc.rawPath
			}
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("%s: status = %d, want %d (body=%s)", tc.name, rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestHTTPHandler_ReadOnlyAndBackendFailures(t *testing.T) {
	t.Parallel()

	// Read-only registry returns 405 for PUT/DELETE while GET works.
	roStore, err := runtimesettings.New(runtimesettings.NewMapSource(nil))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	roReg, err := runtimesettings.NewRegistry(roStore, nil, sampleDefinitions())
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	roHandler := runtimesettings.NewHTTPHandler(roReg)

	// Read-only registry returns 405 with Allow: GET even with empty/invalid body or unsupported methods.
	recROPut := httptest.NewRecorder()
	roHandler.ServeHTTP(recROPut, httptest.NewRequest(http.MethodPut, "/worker.concurrency", nil))
	if recROPut.Code != http.StatusMethodNotAllowed || recROPut.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("read-only PUT = (%d, Allow=%q), want (405, GET)", recROPut.Code, recROPut.Header().Get("Allow"))
	}

	recRODel := httptest.NewRecorder()
	roHandler.ServeHTTP(recRODel, httptest.NewRequest(http.MethodDelete, "/worker.concurrency", nil))
	if recRODel.Code != http.StatusMethodNotAllowed || recRODel.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("read-only DELETE = (%d, Allow=%q), want (405, GET)", recRODel.Code, recRODel.Header().Get("Allow"))
	}

	recROPost := httptest.NewRecorder()
	roHandler.ServeHTTP(recROPost, httptest.NewRequest(http.MethodPost, "/worker.concurrency", nil))
	if recROPost.Code != http.StatusMethodNotAllowed || recROPost.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("read-only POST = (%d, Allow=%q), want (405, GET)", recROPost.Code, recROPost.Header().Get("Allow"))
	}

	// Backend write/delete errors map to 500 without leaking raw DB messages.
	failSrc := &failingWritableSource{
		setErr: errors.New("mongo internal shard credential failure"),
		delErr: errors.New("mongo internal delete failure"),
	}
	failStore, err := runtimesettings.New(failSrc)
	if err != nil {
		t.Fatalf("New(failSrc): %v", err)
	}
	failReg, err := runtimesettings.NewRegistry(failStore, failSrc, sampleDefinitions())
	if err != nil {
		t.Fatalf("NewRegistry(failSrc): %v", err)
	}
	failHandler := runtimesettings.NewHTTPHandler(failReg)

	recSetErr := httptest.NewRecorder()
	failHandler.ServeHTTP(recSetErr, httptest.NewRequest(http.MethodPut, "/worker.concurrency", strings.NewReader(`{"value":"32"}`)))
	if recSetErr.Code != http.StatusInternalServerError || strings.Contains(recSetErr.Body.String(), "mongo") {
		t.Fatalf("backend Set error = (%d, %s), want sanitized 500", recSetErr.Code, recSetErr.Body.String())
	}

	recDelErr := httptest.NewRecorder()
	failHandler.ServeHTTP(recDelErr, httptest.NewRequest(http.MethodDelete, "/worker.concurrency", nil))
	if recDelErr.Code != http.StatusInternalServerError || strings.Contains(recDelErr.Body.String(), "mongo") {
		t.Fatalf("backend Delete error = (%d, %s), want sanitized 500", recDelErr.Code, recDelErr.Body.String())
	}

	// Committed write/reset followed by Store.Refresh failure returns sanitized 500 indicating persistence succeeded.
	failSrc.setErr = nil
	failSrc.delErr = nil
	failSrc.loadErr = errors.New("mongo read replica unavailable")
	recRefreshSet := httptest.NewRecorder()
	failHandler.ServeHTTP(recRefreshSet, httptest.NewRequest(http.MethodPut, "/worker.concurrency", strings.NewReader(`{"value":"32"}`)))
	if recRefreshSet.Code != http.StatusInternalServerError || !strings.Contains(recRefreshSet.Body.String(), "saved") || strings.Contains(recRefreshSet.Body.String(), "mongo") {
		t.Fatalf("refresh failure on PUT = (%d, %s)", recRefreshSet.Code, recRefreshSet.Body.String())
	}
	recRefreshDel := httptest.NewRecorder()
	failHandler.ServeHTTP(recRefreshDel, httptest.NewRequest(http.MethodDelete, "/worker.concurrency", nil))
	if recRefreshDel.Code != http.StatusInternalServerError || !strings.Contains(recRefreshDel.Body.String(), "reset") || strings.Contains(recRefreshDel.Body.String(), "mongo") {
		t.Fatalf("refresh failure on DELETE = (%d, %s)", recRefreshDel.Code, recRefreshDel.Body.String())
	}

	// Empty registry serializes {"settings":[]} instead of null.
	emptyReg, err := runtimesettings.NewRegistry(roStore, nil, nil)
	if err != nil {
		t.Fatalf("NewRegistry(empty): %v", err)
	}
	recEmpty := httptest.NewRecorder()
	runtimesettings.NewHTTPHandler(emptyReg).ServeHTTP(recEmpty, httptest.NewRequest(http.MethodGet, "/", nil))
	if recEmpty.Code != http.StatusOK || recEmpty.Body.String() != `{"settings":[]}` {
		t.Fatalf("empty GET / = (%d, %s), want 200 {\"settings\":[]}", recEmpty.Code, recEmpty.Body.String())
	}
}
