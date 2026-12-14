// SPDX-License-Identifier: MIT

package httputil_test

import (
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/httputil"
	"github.com/stretchr/testify/assert"
)

func TestSanitizeFilename(t *testing.T) {
	assert.Equal(t, "report-2026.pdf", httputil.SanitizeFilename("report-2026.pdf", "fallback.pdf"))
	assert.Equal(t, "etcpasswd", httputil.SanitizeFilename("../../etc/passwd", "fallback.txt"))
	assert.Equal(t, "foobar.txt", httputil.SanitizeFilename(`foo\bar.txt`, "fallback.txt"))
	assert.Equal(t, "fileX-Bad: 1.txt", httputil.SanitizeFilename("file\r\nX-Bad: 1.txt", "fallback.txt"))
	assert.Equal(t, "badnameevil=1.pdf", httputil.SanitizeFilename(`bad"name;evil=1'.pdf`, "fallback.pdf"))
	assert.Equal(t, "clean.txt", httputil.SanitizeFilename("clean\x00\x7f.txt", "fallback.txt"))
	assert.Equal(t, "invoice_fdp.exe", httputil.SanitizeFilename("invoice_\u202efdp.exe", "fallback.txt"))
	assert.Equal(t, "report.pdf", httputil.SanitizeFilename("\ufeff\u0085\u2066report\u2028.pdf", "fallback.pdf"))
	assert.Equal(t, "fallback.csv", httputil.SanitizeFilename("..../....", "fallback.csv"))
	assert.Equal(t, "download", httputil.SanitizeFilename("", ""))
	assert.Equal(t, "download", httputil.SanitizeFilename("   ", "///.."))

	overlong := strings.Repeat("a", 300)
	gotLong := httputil.SanitizeFilename(overlong, "fallback.txt")
	assert.Len(t, []rune(gotLong), 255)
}

func TestFormatContentDisposition(t *testing.T) {
	assert.Equal(t,
		`attachment; filename="report.pdf"`,
		httputil.FormatContentDisposition("attachment", "report.pdf", "fallback.pdf"),
	)
	assert.Equal(t,
		`inline; filename="invoice.pdf"`,
		httputil.FormatContentDisposition(" INLINE ", "invoice.pdf", "fallback.pdf"),
	)
	assert.Equal(t,
		`attachment; filename="evil.txt"`,
		httputil.FormatContentDisposition("bad\r\nheader", "../../evil\r\n.txt", "safe.txt"),
	)
	assert.Equal(t,
		`attachment; filename="download"`,
		httputil.FormatContentDisposition("", "", ""),
	)

	// Non-ASCII filename emits both ASCII fallback and RFC 5987 UTF-8 filename*
	dispUnicode := httputil.FormatContentDisposition("attachment", "résumé 2026.pdf", "resume.pdf")
	assert.Equal(t,
		`attachment; filename="r_sum_ 2026.pdf"; filename*=UTF-8''r%C3%A9sum%C3%A9%202026.pdf`,
		dispUnicode,
	)

	// Pure non-ASCII filename falls back to ASCII fallback or default
	dispCJK := httputil.FormatContentDisposition("attachment", "日本語", "report.pdf")
	assert.Equal(t,
		`attachment; filename="report.pdf"; filename*=UTF-8''%E6%97%A5%E6%9C%AC%E8%AA%9E`,
		dispCJK,
	)

	dispCJKNoASCIIFallback := httputil.FormatContentDisposition("attachment", "日本語", "日本語")
	assert.Equal(t,
		`attachment; filename="download"; filename*=UTF-8''%E6%97%A5%E6%9C%AC%E8%AA%9E`,
		dispCJKNoASCIIFallback,
	)

	// Non-ASCII rune between dots in fallback must not re-introduce ".." in ASCII fallback
	dispDotCollapse := httputil.FormatContentDisposition("attachment", "日本語", "a.é.txt")
	assert.Equal(t,
		`attachment; filename="atxt"; filename*=UTF-8''%E6%97%A5%E6%9C%AC%E8%AA%9E`,
		dispDotCollapse,
	)
}
