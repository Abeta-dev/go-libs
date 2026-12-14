// SPDX-License-Identifier: MIT

package ginmw_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/ginmw"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestTimeout(t *testing.T) {
	t.Run("attaches deadline to normal paths and skips exempt paths", func(t *testing.T) {
		r := gin.New()
		r.Use(ginmw.Timeout(
			200*time.Millisecond,
			nil,
			ginmw.WithTimeoutExemptPaths("", "/events", "/stream/"),
		))
		var sawDeadline bool
		handler := func(c *gin.Context) {
			_, sawDeadline = c.Request.Context().Deadline()
			c.Status(http.StatusOK)
		}
		r.GET("/api/orders", handler)
		r.GET("/events", handler)
		r.GET("/stream/:id", handler)

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/orders", nil))
		assert.True(t, sawDeadline)

		w = httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/events", nil))
		assert.False(t, sawDeadline)

		w = httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/stream/abc", nil))
		assert.False(t, sawDeadline)
	})

	t.Run("non-positive duration is pass-through", func(t *testing.T) {
		r := gin.New()
		r.Use(ginmw.Timeout(-1 * time.Second))
		var sawDeadline bool
		r.GET("/api", func(c *gin.Context) {
			_, sawDeadline = c.Request.Context().Deadline()
			c.Status(http.StatusOK)
		})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api", nil))
		assert.False(t, sawDeadline)
	})
}
