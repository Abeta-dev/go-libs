// SPDX-License-Identifier: MIT

package ginmw

import (
	"net/http"

	"github.com/abeta-dev/go-libs/idempotency"
	"github.com/gin-gonic/gin"
)

// ginNetWriter routes body, status, and flush writes through a net/http writer
// (the idempotency capture recorder) while preserving Gin's lazy WriteHeader
// semantics until WriteHeaderNow, Write, Flush, or handler completion.
type ginNetWriter struct {
	gin.ResponseWriter
	w         http.ResponseWriter
	committed bool
}

func (g *ginNetWriter) commitHeader() {
	if !g.committed {
		g.committed = true
		g.w.WriteHeader(g.Status())
	}
}

func (g *ginNetWriter) WriteHeader(code int) {
	if code >= 100 && code <= 199 && code != http.StatusSwitchingProtocols {
		g.w.WriteHeader(code)
		return
	}
	g.ResponseWriter.WriteHeader(code)
}

func (g *ginNetWriter) WriteHeaderNow() {
	g.commitHeader()
	g.ResponseWriter.WriteHeaderNow()
}

func (g *ginNetWriter) Write(b []byte) (int, error) {
	g.commitHeader()
	return g.w.Write(b)
}

func (g *ginNetWriter) WriteString(s string) (int, error) {
	g.commitHeader()
	return g.w.Write([]byte(s))
}

func (g *ginNetWriter) Flush() {
	g.commitHeader()
	_ = http.NewResponseController(g.w).Flush()
}

func (g *ginNetWriter) Unwrap() http.ResponseWriter {
	return g.w
}

// Idempotency creates a middleware that ensures operations are idempotent
// based on the "Idempotency-Key" header.
//
// It delegates to idempotency.Middleware, so it shares that package's
// behaviour and options: keys are scoped by HTTP method, route path and caller
// (idempotency.WithKeyScope, or a digest of the Authorization/Cookie/X-API-Key
// header by default), a key reused for a different request returns 422
// IDEMPOTENCY_KEY_MISMATCH, bodies above MaxFingerprintBytes fail closed with
// 413 IDEMPOTENCY_BODY_TOO_LARGE, Set-Cookie and sensitive auth headers are
// never stored or replayed, 5xx responses release the key, and lock cleanup
// uses a context detached from the client connection so a disconnect cannot
// strand the key.
//
// Unlike idempotency.Middleware, every HTTP method is checked by default (as
// before); pass idempotency.WithIgnoredMethods to exempt safe methods.
func Idempotency(store idempotency.Store, opts ...idempotency.MiddlewareOption) gin.HandlerFunc {
	mw := idempotency.Middleware(store, append([]idempotency.MiddlewareOption{idempotency.WithIgnoredMethods()}, opts...)...)
	return func(c *gin.Context) {
		reached := false
		orig := c.Writer
		mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reached = true
			c.Request = r
			if w != http.ResponseWriter(orig) {
				gw := &ginNetWriter{ResponseWriter: orig, w: w}
				c.Writer = gw
				defer func() { c.Writer = orig }()
				c.Next()
				gw.commitHeader()
				return
			}
			c.Next()
		})).ServeHTTP(orig, c.Request)
		if !reached {
			c.Abort()
			if !orig.Written() {
				orig.WriteHeaderNow()
			}
		}
	}
}
