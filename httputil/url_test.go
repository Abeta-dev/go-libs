// SPDX-License-Identifier: MIT

package httputil_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/httputil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateSafeURL(t *testing.T) {
	t.Run("valid https URL", func(t *testing.T) {
		got, err := httputil.ValidateSafeURL("  HTTPS://example.com/path?a=1#sec  ", httputil.URLOptions{})
		require.NoError(t, err)
		assert.Equal(t, "https://example.com/path?a=1#sec", got)
		assert.True(t, httputil.IsSafeHTTPSURL("https://example.com/resource"))
		assert.True(t, httputil.IsSafeHTTPURL("https://example.com/resource"))
	})

	t.Run("http allowed only when AllowHTTP is true", func(t *testing.T) {
		_, err := httputil.ValidateSafeURL("http://example.com", httputil.URLOptions{})
		assert.True(t, errors.Is(err, httputil.ErrDisallowedURLScheme))
		assert.False(t, httputil.IsSafeHTTPSURL("http://example.com"))

		got, err := httputil.ValidateSafeURL("http://example.com:8080/health", httputil.URLOptions{AllowHTTP: true})
		require.NoError(t, err)
		assert.Equal(t, "http://example.com:8080/health", got)
		assert.True(t, httputil.IsSafeHTTPURL("http://example.com:8080/health"))
	})

	t.Run("userinfo rejected by default and permitted when enabled", func(t *testing.T) {
		_, err := httputil.ValidateSafeURL("https://user:pass@example.com/a", httputil.URLOptions{})
		assert.True(t, errors.Is(err, httputil.ErrURLUserInfoDisallowed))

		got, err := httputil.ValidateSafeURL("https://user@example.com/a", httputil.URLOptions{AllowUserInfo: true})
		require.NoError(t, err)
		assert.Equal(t, "https://user@example.com/a", got)
	})

	t.Run("max length enforced", func(t *testing.T) {
		longURL := "https://example.com/" + strings.Repeat("a", 50)
		_, err := httputil.ValidateSafeURL(longURL, httputil.URLOptions{MaxLength: 30})
		assert.True(t, errors.Is(err, httputil.ErrURLTooLong))

		tooLongDefault := "https://example.com/" + strings.Repeat("a", httputil.DefaultMaxURLLength)
		_, err = httputil.ValidateSafeURL(tooLongDefault, httputil.URLOptions{})
		assert.True(t, errors.Is(err, httputil.ErrURLTooLong))
	})

	t.Run("invalid and dangerous inputs rejected", func(t *testing.T) {
		invalidCases := []struct {
			raw     string
			wantErr error
		}{
			{"", httputil.ErrInvalidURL},
			{"   ", httputil.ErrInvalidURL},
			{"https://example.com/\r\nX-Injected: 1", httputil.ErrInvalidURL},
			{"https://example.com/\x7f", httputil.ErrInvalidURL},
			{`https://evil.com\@trusted.com`, httputil.ErrInvalidURL},
			{"https://[::1", httputil.ErrInvalidURL},
			{"javascript:alert(1)", httputil.ErrDisallowedURLScheme},
			{"data:text/html,<script>alert(1)</script>", httputil.ErrDisallowedURLScheme},
			{"/relative/path", httputil.ErrDisallowedURLScheme},
			{"https:///missing-host", httputil.ErrInvalidURL},
			{"https://example.com:", httputil.ErrInvalidURL},
			{"https://example.com:0/path", httputil.ErrInvalidURL},
			{"https://example.com:99999/path", httputil.ErrInvalidURL},
			{"https://[fe80::1%25eth0]/", httputil.ErrInvalidURL},
			{"https://localhost../", httputil.ErrInvalidURL},
			{"https://example..com/", httputil.ErrInvalidURL},
			{"https://.example.com/", httputil.ErrInvalidURL},
			{"https://example.com/\u0085c1", httputil.ErrInvalidURL},
			{"https://example.com/\u202ebidi", httputil.ErrInvalidURL},
			{"https://example.com/has space", httputil.ErrInvalidURL},
			{"https:opaque-path", httputil.ErrInvalidURL},
		}
		for _, tc := range invalidCases {
			_, err := httputil.ValidateSafeURL(tc.raw, httputil.URLOptions{AllowHTTP: true})
			assert.True(t, errors.Is(err, tc.wantErr), "input %q: got err=%v want %v", tc.raw, err, tc.wantErr)
		}
	})
}
