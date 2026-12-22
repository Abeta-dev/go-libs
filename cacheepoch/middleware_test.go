// SPDX-License-Identifier: MIT

package cacheepoch_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/abeta-dev/go-libs/cacheepoch"
)

type nonFlusherWriter struct {
	header http.Header
	status int
	body   []byte
}

func (w *nonFlusherWriter) Header() http.Header  { return w.header }
func (w *nonFlusherWriter) WriteHeader(code int) { w.status = code }
func (w *nonFlusherWriter) Write(p []byte) (int, error) {
	w.body = append(w.body, p...)
	return len(p), nil
}

func TestMiddlewareStampsGlobalAndUserEpochs(t *testing.T) {
	t.Parallel()

	mem := cacheepoch.NewMemoryStore()
	ctx := context.Background()
	_, _ = mem.BumpGlobal(ctx)
	_, _ = mem.BumpGlobal(ctx)
	_, _ = mem.BumpUser(ctx, "u-42")
	_, _ = mem.BumpUser(ctx, "u-42")
	_, _ = mem.BumpUser(ctx, "u-42")

	svc, err := cacheepoch.NewService(mem)
	if err != nil {
		t.Fatalf("NewService err = %v", err)
	}

	t.Run("anonymous_default_header", func(t *testing.T) {
		t.Parallel()

		h := cacheepoch.Middleware(svc, nil)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/items", nil))

		if got := rec.Header().Get(cacheepoch.DefaultHeaderName); got != "g:2:u:0" {
			t.Fatalf("X-Cache-Epoch = %q, want g:2:u:0", got)
		}
		if got := rec.Header().Get("Access-Control-Expose-Headers"); got != "" {
			t.Fatalf("unexpected Access-Control-Expose-Headers = %q", got)
		}
	})

	t.Run("authenticated_custom_header_and_invalid_names_ignored", func(t *testing.T) {
		t.Parallel()

		h := cacheepoch.Middleware(
			svc,
			cacheepoch.WithHeaderName("x-custom-epoch"),
			cacheepoch.WithHeaderName("   "),
			cacheepoch.WithHeaderName("X-Evil-Epoch\r\n"),
			cacheepoch.WithHeaderName("Bad Header\r\n"),
			cacheepoch.WithHeaderName("Bad Header"),
			cacheepoch.WithHeaderName("Bad:Header"),
			cacheepoch.WithUserIDFunc(func(r *http.Request) string {
				return r.Header.Get("X-Test-User")
			}),
			cacheepoch.WithExposeHeader(true),
		)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("hello"))
		}))

		req := httptest.NewRequest(http.MethodGet, "/profile", nil)
		req.Header.Set("X-Test-User", "u-42")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if got := rec.Header().Get("X-Custom-Epoch"); got != "g:2:u:3" {
			t.Fatalf("X-Custom-Epoch = %q, want g:2:u:3", got)
		}
		if got := rec.Header().Get("Access-Control-Expose-Headers"); got != "X-Custom-Epoch" {
			t.Fatalf("Access-Control-Expose-Headers = %q, want X-Custom-Epoch", got)
		}
	})
}

func TestMiddlewareExposeHeaderMerging(t *testing.T) {
	t.Parallel()

	mem := cacheepoch.NewMemoryStore()
	svc, err := cacheepoch.NewService(mem)
	if err != nil {
		t.Fatalf("NewService err = %v", err)
	}

	t.Run("merges_existing_headers_non_destructively", func(t *testing.T) {
		t.Parallel()

		h := cacheepoch.Middleware(svc, cacheepoch.WithExposeHeader(true))(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Add("Access-Control-Expose-Headers", "X-Request-ID, , X-Trace-ID")
				w.WriteHeader(http.StatusOK)
			}),
		)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

		want := "X-Request-ID, X-Trace-ID, X-Cache-Epoch"
		if got := rec.Header().Get("Access-Control-Expose-Headers"); got != want {
			t.Fatalf("Access-Control-Expose-Headers = %q, want %q", got, want)
		}
	})

	t.Run("replaces_blank_comma_only_existing_header", func(t *testing.T) {
		t.Parallel()

		h := cacheepoch.Middleware(svc, cacheepoch.WithExposeHeader(true))(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Add("Access-Control-Expose-Headers", " , , ")
				w.WriteHeader(http.StatusOK)
			}),
		)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

		if got := rec.Header().Get("Access-Control-Expose-Headers"); got != "X-Cache-Epoch" {
			t.Fatalf("Access-Control-Expose-Headers = %q, want X-Cache-Epoch", got)
		}
	})

	t.Run("deduplicates_case_insensitively", func(t *testing.T) {
		t.Parallel()

		h := cacheepoch.Middleware(svc, cacheepoch.WithExposeHeader(true))(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Access-Control-Expose-Headers", "X-Request-ID, x-cache-epoch")
				w.WriteHeader(http.StatusOK)
			}),
		)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

		if got := rec.Header().Get("Access-Control-Expose-Headers"); got != "X-Request-ID, x-cache-epoch" {
			t.Fatalf("Access-Control-Expose-Headers = %q, want untouched deduped value", got)
		}
	})

	t.Run("disable_expose_header_overrides_prior_true", func(t *testing.T) {
		t.Parallel()

		h := cacheepoch.Middleware(
			svc,
			cacheepoch.WithExposeHeader(true),
			cacheepoch.WithExposeHeader(false),
		)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/", nil))

		if got := rec.Header().Get("Access-Control-Expose-Headers"); got != "" {
			t.Fatalf("Access-Control-Expose-Headers = %q, want empty", got)
		}
	})
}

func TestMiddlewareLazyHookNestedOrderAndImplicit200(t *testing.T) {
	t.Parallel()

	mem := cacheepoch.NewMemoryStore()
	svc, err := cacheepoch.NewService(mem)
	if err != nil {
		t.Fatalf("NewService err = %v", err)
	}

	t.Run("handler_bump_visible_in_same_response", func(t *testing.T) {
		t.Parallel()

		h := cacheepoch.Middleware(svc,
			cacheepoch.WithUserIDFunc(func(*http.Request) string { return "u-1" }),
		)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := svc.BumpGlobal(r.Context()); err != nil {
				t.Fatalf("BumpGlobal err = %v", err)
			}
			if _, err := svc.BumpUser(r.Context(), "u-1"); err != nil {
				t.Fatalf("BumpUser err = %v", err)
			}
			w.WriteHeader(http.StatusOK)
		}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/evict", nil))

		if got := rec.Header().Get(cacheepoch.DefaultHeaderName); got != "g:1:u:1" {
			t.Fatalf("X-Cache-Epoch = %q, want g:1:u:1", got)
		}
	})

	t.Run("outer_global_preserves_inner_authenticated_header", func(t *testing.T) {
		t.Parallel()

		innerMem := cacheepoch.NewMemoryStore()
		_, _ = innerMem.BumpGlobal(context.Background())
		_, _ = innerMem.BumpUser(context.Background(), "u-9")
		_, _ = innerMem.BumpUser(context.Background(), "u-9")
		innerSvc, err := cacheepoch.NewService(innerMem)
		if err != nil {
			t.Fatalf("NewService err = %v", err)
		}

		outer := cacheepoch.Middleware(innerSvc, cacheepoch.WithExposeHeader(true))
		inner := cacheepoch.Middleware(innerSvc, cacheepoch.WithUserIDFunc(func(*http.Request) string {
			return "u-9"
		}))
		h := outer(inner(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/authed", nil))

		if got := rec.Header().Get(cacheepoch.DefaultHeaderName); got != "g:1:u:2" {
			t.Fatalf("X-Cache-Epoch = %q, want g:1:u:2", got)
		}
		if got := rec.Header().Get("Access-Control-Expose-Headers"); got != "X-Cache-Epoch" {
			t.Fatalf("Access-Control-Expose-Headers = %q, want X-Cache-Epoch", got)
		}
	})

	t.Run("implicit_200_without_write_still_stamps_header", func(t *testing.T) {
		t.Parallel()

		h := cacheepoch.Middleware(svc)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/ping", nil))

		if got := rec.Header().Get(cacheepoch.DefaultHeaderName); got == "" {
			t.Fatal("expected X-Cache-Epoch header on implicit 200 response")
		}
	})
}

func TestMiddlewareResponseWriterContracts(t *testing.T) {
	t.Parallel()

	mem := cacheepoch.NewMemoryStore()
	_, _ = mem.BumpGlobal(context.Background())
	svc, err := cacheepoch.NewService(mem)
	if err != nil {
		t.Fatalf("NewService err = %v", err)
	}

	t.Run("1xx_informational_and_duplicate_WriteHeader", func(t *testing.T) {
		t.Parallel()

		nf := &nonFlusherWriter{header: make(http.Header)}
		h := cacheepoch.Middleware(svc)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusEarlyHints)
			w.WriteHeader(http.StatusOK)
			w.WriteHeader(http.StatusCreated)
		}))
		h.ServeHTTP(nf, httptest.NewRequest(http.MethodGet, "/hints", nil))

		if nf.status != http.StatusOK {
			t.Fatalf("final status = %d, want 200 (duplicate WriteHeader must not forward)", nf.status)
		}
		if got := nf.header.Get(cacheepoch.DefaultHeaderName); got != "g:1:u:0" {
			t.Fatalf("X-Cache-Epoch = %q, want g:1:u:0", got)
		}

		// Nil request does not panic during stamp.
		recNil := httptest.NewRecorder()
		h.ServeHTTP(recNil, nil)
		if got := recNil.Header().Get(cacheepoch.DefaultHeaderName); got != "g:1:u:0" {
			t.Fatalf("nil-req X-Cache-Epoch = %q, want g:1:u:0", got)
		}
	})

	t.Run("flush_and_response_controller_unwrap", func(t *testing.T) {
		t.Parallel()

		h := cacheepoch.Middleware(svc)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			unwrapper, ok := w.(interface{ Unwrap() http.ResponseWriter })
			if !ok || unwrapper.Unwrap() == nil {
				t.Errorf("expected ResponseWriter to implement Unwrap()")
			}
			rc := http.NewResponseController(w)
			if err := rc.Flush(); err != nil {
				t.Errorf("ResponseController.Flush err = %v", err)
			}
			// Also invoke Flusher directly after header is already written.
			w.(http.Flusher).Flush()
		}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/stream", nil))

		if !rec.Flushed {
			t.Fatal("expected underlying ResponseRecorder to be flushed")
		}
		if got := rec.Header().Get(cacheepoch.DefaultHeaderName); got != "g:1:u:0" {
			t.Fatalf("X-Cache-Epoch = %q, want g:1:u:0", got)
		}

		// Non-flusher underlying ResponseWriter does not panic on Flush.
		nf := &nonFlusherWriter{header: make(http.Header)}
		h2 := cacheepoch.Middleware(svc)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.(http.Flusher).Flush()
		}))
		h2.ServeHTTP(nf, httptest.NewRequest(http.MethodGet, "/nonflush", nil))
		if nf.header.Get(cacheepoch.DefaultHeaderName) != "g:1:u:0" {
			t.Fatalf("non-flusher X-Cache-Epoch = %q, want g:1:u:0", nf.header.Get(cacheepoch.DefaultHeaderName))
		}
	})
}

func TestMiddlewareFailOpenSafety(t *testing.T) {
	t.Parallel()

	t.Run("nil_and_uninitialized_service_passthrough", func(t *testing.T) {
		t.Parallel()

		for _, svc := range []*cacheepoch.Service{nil, {}} {
			h := cacheepoch.Middleware(svc)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusAccepted)
			}))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
			if rec.Code != http.StatusAccepted {
				t.Fatalf("status = %d, want 202", rec.Code)
			}
			if got := rec.Header().Get(cacheepoch.DefaultHeaderName); got != "" {
				t.Fatalf("unexpected header %q on nil/uninitialized service", got)
			}
		}
	})

	t.Run("nil_next_handler_safe_noop", func(t *testing.T) {
		t.Parallel()

		svc, _ := cacheepoch.NewService(cacheepoch.NewMemoryStore())
		h := cacheepoch.Middleware(svc)(nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})

	t.Run("cold_store_outage_fails_open", func(t *testing.T) {
		t.Parallel()

		failingStore := &hookStore{
			readFn: func(context.Context, string) (uint64, uint64, error) {
				return 0, 0, errors.New("database unreachable")
			},
		}
		svc, err := cacheepoch.NewService(failingStore)
		if err != nil {
			t.Fatalf("NewService err = %v", err)
		}

		h := cacheepoch.Middleware(svc, cacheepoch.WithExposeHeader(true))(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("still served"))
			}),
		)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/orders", nil))

		if rec.Code != http.StatusOK || rec.Body.String() != "still served" {
			t.Fatalf("fail-open response = (%d, %q), want (200, still served)", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get(cacheepoch.DefaultHeaderName); got != "" {
			t.Fatalf("expected omitted header on cold store failure, got %q", got)
		}
	})
}
