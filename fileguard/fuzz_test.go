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
	f.Add([]byte("%PDF-1.7\n5 0 obj << /Type /ObjStm /N 1 /First 4 /Filter /Fl /DP << /Predictor 1 >> >>\nstream\r\nx\x9c3T0P\xa8\xae\x06\x00\x05\xd5\x01\xd8\nendstream\n(a) <ab> % c\n"), "application/pdf")
	f.Add([]byte("\xFF\xFE<\x00s\x00c\x00r\x00i\x00p\x00t\x00>\x00"), "application/octet-stream")
	f.Add([]byte("<details open ontoggle=alert(1)>"), "text/plain")
	f.Add([]byte(`<input onfocus=alert(1) autofocus>`), "image/png")
	f.Add([]byte("PK\x03\x04corrupt"), "application/zip")
	f.Add([]byte("Handle,Title,Body (HTML)\ntee,Tee,\"<p>Cotton</p>\"\n"), "text/csv")
	f.Add([]byte("\xEF\xBB\xBF<?php echo 1; ?>"), "text/csv")
	f.Add([]byte("MZ\x90\x00"), "text/csv")
	f.Add([]byte(""), "")

	v := fileguard.New(
		fileguard.WithMaxPayloadBytes(64<<10),
		fileguard.WithMaxZipEntries(16),
		fileguard.WithMaxUncompressedBytes(128<<10),
		fileguard.WithMaxZipEntryBytes(32<<10),
		fileguard.WithMaxCompressionRatio(50.0),
	)
	vHardened := fileguard.New(
		fileguard.WithMaxPayloadBytes(64<<10),
		fileguard.WithMaxZipEntries(16),
		fileguard.WithMaxUncompressedBytes(128<<10),
		fileguard.WithMaxZipEntryBytes(32<<10),
		fileguard.WithMaxCompressionRatio(50.0),
		fileguard.WithImagePolyglotScanBytes(4096),
		fileguard.WithTextMarkupPrefixBytes(64),
	)

	f.Fuzz(func(t *testing.T, data []byte, declaredMIME string) {
		if len(data) > 64<<10 {
			data = data[:64<<10]
		}
		for _, verifier := range []*fileguard.Verifier{v, vHardened} {
			res, err := verifier.Verify(data, declaredMIME)
			if err != nil {
				continue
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
		}
	})
}
