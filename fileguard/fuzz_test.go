// SPDX-License-Identifier: MIT

package fileguard_test

import (
	"testing"

	"github.com/abeta-dev/go-libs/fileguard"
)

func FuzzVerify(f *testing.F) {
	f.Add([]byte("hello plain text"), "text/plain")
	f.Add([]byte("\x89PNG\r\n\x1a\n0123456789abcdef"), "image/png")
	f.Add([]byte("%PDF-1.7\n%clean"), "application/pdf")
	f.Add([]byte("\xFF\xFE<\x00s\x00c\x00r\x00i\x00p\x00t\x00>\x00"), "application/octet-stream")
	f.Add([]byte("<details open ontoggle=alert(1)>"), "text/plain")
	f.Add([]byte(`<input onfocus=alert(1) autofocus>`), "image/png")
	f.Add([]byte("PK\x03\x04corrupt"), "application/zip")
	f.Add([]byte(""), "")

	v := fileguard.New(
		fileguard.WithMaxPayloadBytes(64<<10),
		fileguard.WithMaxZipEntries(16),
		fileguard.WithMaxUncompressedBytes(128<<10),
		fileguard.WithMaxCompressionRatio(50.0),
	)

	f.Fuzz(func(t *testing.T, data []byte, declaredMIME string) {
		if len(data) > 64<<10 {
			data = data[:64<<10]
		}
		res, err := v.Verify(data, declaredMIME)
		if err != nil {
			return
		}
		if res.DetectedMIME == "" {
			t.Fatalf("Verify succeeded with empty DetectedMIME for len=%d", len(data))
		}
		if res.Size != int64(len(data)) {
			t.Fatalf("Size = %d, want %d", res.Size, len(data))
		}
		if res.UncompressedBytes > 128<<10 {
			t.Fatalf("UncompressedBytes = %d exceeds cap", res.UncompressedBytes)
		}
	})
}
