// SPDX-License-Identifier: MIT

package httpmw_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/httpmw"
)

func TestTimeout(t *testing.T) {
	t.Run("attaches deadline to normal paths and skips exempt exact and prefix paths", func(t *testing.T) {
		mw := httpmw.Timeout(
			200*time.Millisecond,
			nil,
			httpmw.WithTimeoutExemptPaths("", "/events", "/stream/"),
		)

		var sawDeadline bool
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, sawDeadline = r.Context().Deadline()
			w.WriteHeader(http.StatusOK)
		}))

		// Normal path gets deadline
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/orders", nil))
		if !sawDeadline {
			t.Fatal("expected deadline on /api/orders")
		}

		// Exempt exact path gets no deadline
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/events", nil))
		if sawDeadline {
			t.Fatal("expected no deadline on exempt exact path /events")
		}

		// Exempt prefix path gets no deadline
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/stream/chat-1", nil))
		if sawDeadline {
			t.Fatal("expected no deadline on exempt prefix path /stream/chat-1")
		}

		// Exact trailing-slash prefix path gets no deadline
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/stream/", nil))
		if sawDeadline {
			t.Fatal("expected no deadline on exempt prefix path /stream/")
		}

		// Path-traversal attempt from exempt prefix MUST receive a deadline
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/stream/../api/orders", nil))
		if !sawDeadline {
			t.Fatal("expected deadline on path-traversal bypass /stream/../api/orders")
		}

		// Nil URL safely gets deadline without panicking
		reqNilURL := httptest.NewRequest(http.MethodGet, "/api/orders", nil)
		reqNilURL.URL = nil
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, reqNilURL)
		if !sawDeadline {
			t.Fatal("expected deadline when r.URL is nil")
		}
	})

	t.Run("non-positive duration is pass-through", func(t *testing.T) {
		mw := httpmw.Timeout(0)
		var sawDeadline bool
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, sawDeadline = r.Context().Deadline()
			w.WriteHeader(http.StatusOK)
		}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/orders", nil))
		if sawDeadline {
			t.Fatal("expected no deadline when timeout <= 0")
		}
	})
}
