// SPDX-License-Identifier: MIT

package idgen_test

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/idgen"
)

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("rng failure")
}

func TestGenerator_AllAlphabetsSplitAndValidate(t *testing.T) {
	t.Parallel()

	alphabets := []struct {
		name     string
		alphabet idgen.Alphabet
		badChar  string
	}{
		{"base62", idgen.AlphabetBase62, "-"},
		{"base32", idgen.AlphabetBase32, "9"},
		{"base64url", idgen.AlphabetBase64URL, "!"},
		{"hex", idgen.AlphabetHex, "g"},
	}

	for _, tc := range alphabets {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g, err := idgen.NewGenerator(
				nil,
				idgen.WithAlphabet(tc.alphabet),
				idgen.WithEntropyBytes(16),
				idgen.WithSeparator("_"),
			)
			if err != nil {
				t.Fatalf("NewGenerator(%s): %v", tc.name, err)
			}
			id, err := g.New("usr")
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			prefix, tok, ok := g.Split(id)
			if !ok || prefix != "usr" || tok == "" {
				t.Fatalf("Split(%q) = (%q, %q, %v)", id, prefix, tok, ok)
			}
			if !g.Validate(id, "usr") {
				t.Fatalf("Validate(%q, usr) = false", id)
			}
			if !idgen.Validate(id, "usr") {
				t.Fatalf("pkg Validate(%q, usr) = false", id)
			}
			if g.Validate(id, "org") {
				t.Fatalf("Validate wrong prefix returned true")
			}
			if g.Validate(id, "1bad") {
				t.Fatalf("Validate invalid expected prefix returned true")
			}
			badID := "usr_" + tc.badChar + tok[1:]
			if g.Validate(badID, "usr") {
				t.Fatalf("Validate(%q) with bad alphabet char returned true", badID)
			}
		})
	}

	// Zero-filled entropy pads Base62 to fixed width deterministically.
	zeroGen, err := idgen.NewGenerator(
		idgen.WithEntropyBytes(16),
		idgen.WithAlphabet(idgen.AlphabetBase62),
		idgen.WithReader(bytes.NewReader(make([]byte, 32))),
		idgen.WithSeparator("-"),
	)
	if err != nil {
		t.Fatalf("zeroGen: %v", err)
	}
	zeroID := zeroGen.MustNew("ord2")
	if !strings.HasPrefix(zeroID, "ord2-000000") || !zeroGen.Validate(zeroID, "ord2") {
		t.Fatalf("zeroID = %q", zeroID)
	}

	// Base64URL token containing '_' still splits cleanly on first separator.
	if p, tok, ok := idgen.Split("usr_abc_def_123"); !ok || p != "usr" || tok != "abc_def_123" {
		t.Fatalf("Split with underscore in token = (%q, %q, %v)", p, tok, ok)
	}
	if _, _, ok := idgen.Split("no_sep_missing"); !ok {
		t.Fatal("expected valid split")
	}
	if _, _, ok := idgen.Split("noseparator"); ok {
		t.Fatal("expected Split without separator to fail")
	}
	if _, _, ok := idgen.Split("usr_"); ok {
		t.Fatal("expected Split with empty token to fail")
	}
	if idgen.Validate("usr_short", "usr") {
		t.Fatal("expected short token to fail Validate")
	}
	if idgen.Validate("usr_"+strings.Repeat("a", 129), "usr") {
		t.Fatal("expected >128-char token to fail Validate")
	}
	if idgen.Validate("usr_12345678", "1bad") {
		t.Fatal("expected invalid expectedPrefix to fail Validate")
	}

	// Maximum 64-byte all-0xFF entropy encodes cleanly in stack-allocated Base62 (width 86).
	maxGen, err := idgen.NewGenerator(
		idgen.WithEntropyBytes(idgen.MaxEntropyBytes),
		idgen.WithAlphabet(idgen.AlphabetBase62),
		idgen.WithReader(bytes.NewReader(bytes.Repeat([]byte{0xFF}, idgen.MaxEntropyBytes))),
	)
	if err != nil {
		t.Fatalf("maxGen: %v", err)
	}
	maxID := maxGen.MustNew("max")
	if !maxGen.Validate(maxID, "max") || !idgen.Validate(maxID, "max") {
		t.Fatalf("maxID %q failed validation", maxID)
	}

	// Nil *Generator methods fail closed instead of panicking.
	var nilGen *idgen.Generator
	if _, err := nilGen.New("usr"); !errors.Is(err, idgen.ErrNilGenerator) {
		t.Fatalf("nilGen.New err = %v, want ErrNilGenerator", err)
	}
	if _, _, ok := nilGen.Split("usr_12345678"); ok {
		t.Fatal("nilGen.Split returned ok=true")
	}
	if nilGen.Validate("usr_12345678", "usr") {
		t.Fatal("nilGen.Validate returned true")
	}
}

func TestGenerator_ErrorsAndPanics(t *testing.T) {
	t.Parallel()

	// Invalid entropy.
	for _, n := range []int{0, 7, 65} {
		if _, err := idgen.NewGenerator(idgen.WithEntropyBytes(n)); !errors.Is(err, idgen.ErrInvalidEntropy) {
			t.Fatalf("entropy %d err = %v, want ErrInvalidEntropy", n, err)
		}
	}

	// Invalid separators.
	for _, sep := range []string{"", "__", " ", "a", "9", "\x7f"} {
		if _, err := idgen.NewGenerator(idgen.WithSeparator(sep)); !errors.Is(err, idgen.ErrInvalidSeparator) {
			t.Fatalf("sep %q err = %v, want ErrInvalidSeparator", sep, err)
		}
	}

	// Invalid alphabet.
	if _, err := idgen.NewGenerator(idgen.WithAlphabet(idgen.Alphabet(99))); !errors.Is(err, idgen.ErrInvalidAlphabet) {
		t.Fatalf("invalid alphabet err = %v, want ErrInvalidAlphabet", err)
	}

	// Invalid prefixes.
	for _, badPrefix := range []string{"", "1usr", "usr_1", "usr-1", strings.Repeat("a", 33)} {
		if _, err := idgen.New(badPrefix); !errors.Is(err, idgen.ErrInvalidPrefix) {
			t.Fatalf("prefix %q err = %v, want ErrInvalidPrefix", badPrefix, err)
		}
	}

	// Failing reader & one-shot New error propagation.
	if _, err := idgen.New("usr", idgen.WithEntropyBytes(1)); !errors.Is(err, idgen.ErrInvalidEntropy) {
		t.Fatalf("one-shot invalid entropy err = %v", err)
	}
	if _, err := idgen.New("usr", idgen.WithReader(failingReader{})); err == nil {
		t.Fatal("expected error from failing reader")
	}

	// MustNew success and panics.
	id := idgen.MustNew("tok", idgen.WithReader(nil))
	if !idgen.Validate(id, "tok") {
		t.Fatalf("MustNew generated invalid id %q", id)
	}

	assertPanics := func(fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic")
			}
		}()
		fn()
	}
	assertPanics(func() { idgen.MustNew("1bad") })
	g, _ := idgen.NewGenerator()
	assertPanics(func() { g.MustNew("1bad") })
}

func ExampleNew() {
	id, _ := idgen.New("usr", idgen.WithReader(bytes.NewReader(bytes.Repeat([]byte{0x01}, 16))))
	prefix, _, ok := idgen.Split(id)
	fmt.Println(prefix, ok, idgen.Validate(id, "usr"))
	// Output:
	// usr true true
}
