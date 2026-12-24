// SPDX-License-Identifier: MIT

package ginmw

import (
	"net/http"

	"github.com/abeta-dev/go-libs/idempotency"
	"github.com/gin-gonic/gin"
)

// ginNetWriter routes body and status writes through a net/http writer (the
// idempotency capture recorder) while keeping gin's writer for everything else.
type ginNetWriter struct {
	gin.ResponseWriter
	w http.ResponseWriter
}

func (g *ginNetWriter) WriteHeader(code int) { g.w.WriteHeader(code) }

func (g *ginNetWriter) WriteHeaderNow() {
	if !g.Written() {
		g.w.WriteHeader(g.Status())
	}
	g.ResponseWriter.WriteHeaderNow()
}

func (g *ginNetWriter) Write(b []byte) (int, error) { return g.w.Write(b) }

func (g *ginNetWriter) WriteString(s string) (int, error) { return g.w.Write([]byte(s)) }

// Idempotency creates a middleware that ensures operations are idempotent
// based on the "Idempotency-Key" header.
//
// It delegates to idempotency.Middleware, so it shares that package's
// behaviour and options: keys are scoped by HTTP method, route path and caller
// (idempotency.WithKeyScope, or a digest of the Authorization/Cookie header by
// default), a key reused for a different request body returns 422
// IDEMPOTENCY_KEY_MISMATCH, Set-Cookie is never replayed, 5xx responses
// release the key, and lock cleanup uses a context detached from the client
// connection so a disconnect cannot strand the key.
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
				c.Writer = &ginNetWriter{ResponseWriter: orig, w: w}
				defer func() { c.Writer = orig }()
			}
			c.Next()
		})).ServeHTTP(orig, c.Request)
		if !reached {
			c.Abort()
		}
	}
}
