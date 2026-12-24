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
	header          http.Header
	status          int
	informationalAt []int
	headerAt1xx     []string
	body            []byte
}

func (w *nonFlusherWriter) Header() http.Header { return w.header }
func (w *nonFlusherWriter) WriteHeader(code int) {
	if code >= 100 && code <= 199 && code != http.StatusSwitchingProtocols {
		w.informationalAt = append(w.informationalAt, code)
		w.headerAt1xx = append(w.headerAt1xx, w.header.Get(cacheepoch.DefaultHeaderName))
		return
	}
	w.status = code
}
func (w *nonFlusherWriter) Write(p []byte) (int, error) {
	w.body = append(w.body, p...)
	return len(p), nil
}

// unwrapOnlyWriter models a Go 1.20+ middleware wrapper that implements
// Unwrap() http.ResponseWriter without directly implementing http.Flusher.
type unwrapOnlyWriter struct {
	w http.ResponseWriter
}

func (u *unwrapOnlyWriter) Header() http.Header         { return u.w.Header() }
func (u *unwrapOnlyWriter) WriteHeader(code int)        { u.w.WriteHeader(code) }
func (u *unwrapOnlyWriter) Write(p []byte) (int, error) { return u.w.Write(p) }
func (u *unwrapOnlyWriter) Unwrap() http.ResponseWriter { return u.w }

// flushErrorWriter models a Go 1.20+ ResponseWriter implementing FlushError() error.
type flushErrorWriter struct {
	header      http.Header
	status      int
	headerAtFlu string
	flushed     bool
	flushErr    error
}

func (f *flushErrorWriter) Header() http.Header         { return f.header }
func (f *flushErrorWriter) WriteHeader(code int)        { f.status = code }
func (f *flushErrorWriter) Write(p []byte) (int, error) { return len(p), nil }
func (f *flushErrorWriter) FlushError() error {
	f.flushed = true
	f.headerAtFlu = f.header.Get(cacheepoch.DefaultHeaderName)
	return f.flushErr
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

func TestMiddlewareGlobalOnlyAndOmitZeroUser(t *testing.T) {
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

	t.Run("global_only_stamps_g_n_on_public_401_and_skips_user_extractor", func(t *testing.T) {
		t.Parallel()

		userCalled := false
		h := cacheepoch.Middleware(
			svc,
			cacheepoch.WithUserIDFunc(func(*http.Request) string {
				userCalled = true
				return "u-42"
			}),
			cacheepoch.WithGlobalOnly(true),
			cacheepoch.WithExposeHeader(true),
		)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/private" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			// Implicit empty 200 OK without WriteHeader/Write.
		}))

		rec401 := httptest.NewRecorder()
		h.ServeHTTP(rec401, httptest.NewRequest(http.MethodGet, "/private", nil))
		if rec401.Code != http.StatusUnauthorized {
			t.Fatalf("401 status = %d, want 401", rec401.Code)
		}
		if vals := rec401.Header().Values(cacheepoch.DefaultHeaderName); len(vals) != 1 || vals[0] != "g:2" {
			t.Fatalf("401 X-Cache-Epoch values = %v, want [g:2]", vals)
		}

		recPublic := httptest.NewRecorder()
		h.ServeHTTP(recPublic, httptest.NewRequest(http.MethodGet, "/public", nil))
		if vals := recPublic.Header().Values(cacheepoch.DefaultHeaderName); len(vals) != 1 || vals[0] != "g:2" {
			t.Fatalf("public implicit 200 X-Cache-Epoch values = %v, want [g:2]", vals)
		}
		if userCalled {
			t.Fatal("WithGlobalOnly(true) must not invoke WithUserIDFunc")
		}
	})

	t.Run("global_only_outer_preserves_inner_authenticated_header_without_duplicates", func(t *testing.T) {
		t.Parallel()

		outer := cacheepoch.Middleware(svc, cacheepoch.WithGlobalOnly(true), cacheepoch.WithExposeHeader(true))
		inner := cacheepoch.Middleware(svc, cacheepoch.WithUserIDFunc(func(r *http.Request) string {
			return r.Header.Get("X-Test-User")
		}))

		h := outer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Test-User") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			inner(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			})).ServeHTTP(w, r)
		}))

		// Unauthenticated 401 -> outer stamps global-only g:2.
		rec401 := httptest.NewRecorder()
		h.ServeHTTP(rec401, httptest.NewRequest(http.MethodGet, "/api/me", nil))
		if vals := rec401.Header().Values(cacheepoch.DefaultHeaderName); len(vals) != 1 || vals[0] != "g:2" {
			t.Fatalf("unauthenticated X-Cache-Epoch = %v, want [g:2]", vals)
		}

		// Authenticated -> inner stamps g:2:u:3, outer leaves untouched with zero duplicate headers.
		reqAuthed := httptest.NewRequest(http.MethodGet, "/api/me", nil)
		reqAuthed.Header.Set("X-Test-User", "u-42")
		recAuthed := httptest.NewRecorder()
		h.ServeHTTP(recAuthed, reqAuthed)
		if vals := recAuthed.Header().Values(cacheepoch.DefaultHeaderName); len(vals) != 1 || vals[0] != "g:2:u:3" {
			t.Fatalf("authenticated X-Cache-Epoch = %v, want [g:2:u:3]", vals)
		}
		if got := recAuthed.Header().Get("Access-Control-Expose-Headers"); got != cacheepoch.DefaultHeaderName {
			t.Fatalf("Access-Control-Expose-Headers = %q, want %q", got, cacheepoch.DefaultHeaderName)
		}
	})

	t.Run("omit_zero_user_omits_u_0_and_emits_nonzero_user", func(t *testing.T) {
		t.Parallel()

		h := cacheepoch.Middleware(
			svc,
			cacheepoch.WithUserIDFunc(func(r *http.Request) string {
				return r.Header.Get("X-Test-User")
			}),
			cacheepoch.WithOmitZeroUser(true),
		)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

		// Anonymous -> g:2.
		recAnon := httptest.NewRecorder()
		h.ServeHTTP(recAnon, httptest.NewRequest(http.MethodGet, "/catalog", nil))
		if got := recAnon.Header().Get(cacheepoch.DefaultHeaderName); got != "g:2" {
			t.Fatalf("anonymous X-Cache-Epoch = %q, want g:2", got)
		}

		// Authenticated user with zero epoch -> g:2.
		reqFresh := httptest.NewRequest(http.MethodGet, "/me", nil)
		reqFresh.Header.Set("X-Test-User", "u-fresh")
		recFresh := httptest.NewRecorder()
		h.ServeHTTP(recFresh, reqFresh)
		if got := recFresh.Header().Get(cacheepoch.DefaultHeaderName); got != "g:2" {
			t.Fatalf("zero-epoch user X-Cache-Epoch = %q, want g:2", got)
		}

		// Authenticated user with non-zero epoch -> g:2:u:3.
		reqBumped := httptest.NewRequest(http.MethodGet, "/me", nil)
		reqBumped.Header.Set("X-Test-User", "u-42")
		recBumped := httptest.NewRecorder()
		h.ServeHTTP(recBumped, reqBumped)
		if got := recBumped.Header().Get(cacheepoch.DefaultHeaderName); got != "g:2:u:3" {
			t.Fatalf("bumped user X-Cache-Epoch = %q, want g:2:u:3", got)
		}
	})

	t.Run("disable_options_override_prior_true", func(t *testing.T) {
		t.Parallel()

		h := cacheepoch.Middleware(
			svc,
			cacheepoch.WithGlobalOnly(true),
			cacheepoch.WithGlobalOnly(false),
			cacheepoch.WithOmitZeroUser(true),
			cacheepoch.WithOmitZeroUser(false),
		)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		if got := rec.Header().Get(cacheepoch.DefaultHeaderName); got != "g:2:u:0" {
			t.Fatalf("reverted default X-Cache-Epoch = %q, want g:2:u:0", got)
		}
	})
}

func TestMiddlewareFlushUnwrapOnlyAnd1xxInformational(t *testing.T) {
	t.Parallel()

	t.Run("flush_delegates_through_unwrap_only_wrapper_for_sse", func(t *testing.T) {
		t.Parallel()

		mem := cacheepoch.NewMemoryStore()
		_, _ = mem.BumpGlobal(context.Background())
		svc, err := cacheepoch.NewService(mem)
		if err != nil {
			t.Fatalf("NewService err = %v", err)
		}

		h := cacheepoch.Middleware(svc, cacheepoch.WithGlobalOnly(true))(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: ping\n\n"))
				// Direct http.Flusher call must unwrap through unwrapOnlyWriter via ResponseController.
				w.(http.Flusher).Flush()
			}),
		)

		rec := httptest.NewRecorder()
		wrapped := &unwrapOnlyWriter{w: rec}
		h.ServeHTTP(wrapped, httptest.NewRequest(http.MethodGet, "/events", nil))

		if !rec.Flushed {
			t.Fatal("expected Flush() to unwrap through Go 1.20+ Unwrap-only wrapper")
		}
		if got := rec.Header().Get(cacheepoch.DefaultHeaderName); got != "g:1" {
			t.Fatalf("SSE X-Cache-Epoch = %q, want g:1", got)
		}

		// Also verify http.NewResponseController(w).Flush() before Write stamps and flushes through Unwrap-only wrapper.
		hRC := cacheepoch.Middleware(svc, cacheepoch.WithGlobalOnly(true))(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if err := http.NewResponseController(w).Flush(); err != nil {
					t.Errorf("ResponseController.Flush err = %v", err)
				}
			}),
		)
		rec2 := httptest.NewRecorder()
		hRC.ServeHTTP(&unwrapOnlyWriter{w: rec2}, httptest.NewRequest(http.MethodGet, "/events2", nil))
		if !rec2.Flushed {
			t.Fatal("expected ResponseController.Flush() to flush underlying recorder through Unwrap-only wrapper")
		}
		if got := rec2.Header().Get(cacheepoch.DefaultHeaderName); got != "g:1" {
			t.Fatalf("ResponseController SSE X-Cache-Epoch = %q, want g:1", got)
		}
	})

	t.Run("1xx_does_not_stamp_prematurely_and_implicit_200_stamps_latest_epoch", func(t *testing.T) {
		t.Parallel()

		mem := cacheepoch.NewMemoryStore()
		_, _ = mem.BumpGlobal(context.Background())
		svc, err := cacheepoch.NewService(mem)
		if err != nil {
			t.Fatalf("NewService err = %v", err)
		}

		nf := &nonFlusherWriter{header: make(http.Header)}
		h := cacheepoch.Middleware(svc, cacheepoch.WithGlobalOnly(true))(
			http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusEarlyHints)
				w.WriteHeader(http.StatusProcessing)
				if _, err := svc.BumpGlobal(r.Context()); err != nil {
					t.Fatalf("BumpGlobal err = %v", err)
				}
				// Return without WriteHeader(200) or Write -> implicit 200 must stamp g:2.
			}),
		)
		h.ServeHTTP(nf, httptest.NewRequest(http.MethodGet, "/hints", nil))

		if len(nf.informationalAt) != 2 || nf.informationalAt[0] != http.StatusEarlyHints || nf.informationalAt[1] != http.StatusProcessing {
			t.Fatalf("informational status codes = %v, want [103 102]", nf.informationalAt)
		}
		for i, hdr := range nf.headerAt1xx {
			if hdr != "" {
				t.Fatalf("premature X-Cache-Epoch %q stamped during 1xx #%d", hdr, i)
			}
		}
		if got := nf.header.Get(cacheepoch.DefaultHeaderName); got != "g:2" {
			t.Fatalf("final implicit 200 X-Cache-Epoch = %q, want g:2", got)
		}
	})

	t.Run("101_switching_protocols_commits_and_stamps_header", func(t *testing.T) {
		t.Parallel()

		mem := cacheepoch.NewMemoryStore()
		_, _ = mem.BumpGlobal(context.Background())
		svc, err := cacheepoch.NewService(mem)
		if err != nil {
			t.Fatalf("NewService err = %v", err)
		}

		nf := &nonFlusherWriter{header: make(http.Header)}
		h := cacheepoch.Middleware(svc, cacheepoch.WithGlobalOnly(true))(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusSwitchingProtocols)
				w.WriteHeader(http.StatusOK) // duplicate must be ignored
			}),
		)
		h.ServeHTTP(nf, httptest.NewRequest(http.MethodGet, "/ws", nil))

		if nf.status != http.StatusSwitchingProtocols {
			t.Fatalf("status = %d, want 101", nf.status)
		}
		if got := nf.header.Get(cacheepoch.DefaultHeaderName); got != "g:1" {
			t.Fatalf("101 X-Cache-Epoch = %q, want g:1", got)
		}
	})

	t.Run("response_controller_flush_error_and_non_flusher_semantics", func(t *testing.T) {
		t.Parallel()

		mem := cacheepoch.NewMemoryStore()
		_, _ = mem.BumpGlobal(context.Background())
		svc, err := cacheepoch.NewService(mem)
		if err != nil {
			t.Fatalf("NewService err = %v", err)
		}

		// 1. Non-flusher returns http.ErrNotSupported without prematurely committing 200.
		nf := &nonFlusherWriter{header: make(http.Header)}
		hNF := cacheepoch.Middleware(svc, cacheepoch.WithGlobalOnly(true))(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if err := http.NewResponseController(w).Flush(); !errors.Is(err, http.ErrNotSupported) {
					t.Errorf("non-flusher Flush err = %v, want http.ErrNotSupported", err)
				}
				w.WriteHeader(http.StatusNotImplemented)
			}),
		)
		hNF.ServeHTTP(nf, httptest.NewRequest(http.MethodGet, "/noflush", nil))
		if nf.status != http.StatusNotImplemented {
			t.Fatalf("non-flusher status = %d, want 501 (Flush must not commit 200 on ErrNotSupported)", nf.status)
		}
		if got := nf.header.Get(cacheepoch.DefaultHeaderName); got != "g:1" {
			t.Fatalf("non-flusher X-Cache-Epoch = %q, want g:1", got)
		}

		// 2. Nil unwrap target returns http.ErrNotSupported safely.
		hNilUnwrap := cacheepoch.Middleware(svc, cacheepoch.WithGlobalOnly(true))(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if err := http.NewResponseController(w).Flush(); !errors.Is(err, http.ErrNotSupported) {
					t.Errorf("nil-unwrap Flush err = %v, want http.ErrNotSupported", err)
				}
			}),
		)
		nilWrap := &nilUnwrapNonFlusher{header: make(http.Header)}
		hNilUnwrap.ServeHTTP(nilWrap, httptest.NewRequest(http.MethodGet, "/nilunwrap", nil))
		if got := nilWrap.header.Get(cacheepoch.DefaultHeaderName); got != "g:1" {
			t.Fatalf("nil-unwrap X-Cache-Epoch = %q, want g:1", got)
		}

		// 3. FlushError writer stamps X-Cache-Epoch BEFORE flush and propagates underlying errors.
		wantErr := errors.New("broken pipe")
		few := &flushErrorWriter{header: make(http.Header), flushErr: wantErr}
		hFE := cacheepoch.Middleware(svc, cacheepoch.WithGlobalOnly(true))(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if err := http.NewResponseController(w).Flush(); !errors.Is(err, wantErr) {
					t.Errorf("FlushError err = %v, want %v", err, wantErr)
				}
			}),
		)
		hFE.ServeHTTP(few, httptest.NewRequest(http.MethodGet, "/flusherr", nil))
		if !few.flushed || few.status != http.StatusOK || few.headerAtFlu != "g:1" {
			t.Fatalf("flushErrorWriter state = (flushed=%v status=%d headerAtFlush=%q), want (true, 200, g:1)", few.flushed, few.status, few.headerAtFlu)
		}
	})
}

type nilUnwrapNonFlusher struct {
	header http.Header
}

func (n *nilUnwrapNonFlusher) Header() http.Header         { return n.header }
func (n *nilUnwrapNonFlusher) WriteHeader(int)             {}
func (n *nilUnwrapNonFlusher) Write(p []byte) (int, error) { return len(p), nil }
func (n *nilUnwrapNonFlusher) Unwrap() http.ResponseWriter { return nil }
