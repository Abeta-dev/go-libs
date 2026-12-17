// SPDX-License-Identifier: MIT

// Package idgen provides a zero-dependency cryptographically random prefixed
// public identifier generator with configurable entropy size, encoding
// alphabet strategy (Base62, Base32, Base64URL, Hex), separator, validation,
// and unambiguous prefix splitting.
package idgen

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"strings"
)

const (
	// DefaultEntropyBytes is the default number of CSPRNG bytes per ID (128 bits).
	DefaultEntropyBytes = 16
	// MinEntropyBytes is the minimum permitted entropy size (64 bits).
	MinEntropyBytes = 8
	// MaxEntropyBytes is the maximum permitted entropy size (512 bits).
	MaxEntropyBytes = 64
	// DefaultSeparator separates the prefix from the random token.
	DefaultSeparator = "_"

	maxPrefixLen   = 32
	minTokenLength = 8
	base62Chars    = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
)

var (
	// ErrInvalidPrefix is returned when a prefix is empty, too long, or contains non-alphanumeric characters.
	ErrInvalidPrefix = errors.New("idgen: prefix must start with an ASCII letter and contain 1-32 ASCII letters or digits")
	// ErrInvalidEntropy is returned when entropy bytes is outside [MinEntropyBytes, MaxEntropyBytes].
	ErrInvalidEntropy = errors.New("idgen: entropy bytes must be between 8 and 64")
	// ErrInvalidSeparator is returned when the separator is not a single printable non-alphanumeric ASCII character.
	ErrInvalidSeparator = errors.New("idgen: separator must be a single printable non-alphanumeric ASCII character")
	// ErrInvalidAlphabet is returned when an unknown Alphabet strategy is selected.
	ErrInvalidAlphabet = errors.New("idgen: invalid alphabet")
)

var (
	base32LowerNoPad = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)
	big62            = big.NewInt(62)
)

// Alphabet selects the token encoding strategy used by a Generator.
type Alphabet int

const (
	// AlphabetBase62 encodes random bytes as fixed-length URL-safe Base62 ([0-9A-Za-z]).
	AlphabetBase62 Alphabet = iota
	// AlphabetBase32 encodes random bytes as lowercase RFC 4648 Base32 without padding ([a-z2-7]).
	AlphabetBase32
	// AlphabetBase64URL encodes random bytes as unpadded RFC 4648 URL-safe Base64 ([A-Za-z0-9_-]).
	AlphabetBase64URL
	// AlphabetHex encodes random bytes as lowercase hexadecimal ([0-9a-f]).
	AlphabetHex
)

type config struct {
	entropyBytes int
	alphabet     Alphabet
	separator    string
	reader       io.Reader
}

// Option configures a Generator or one-shot New/MustNew call.
type Option func(*config)

// WithEntropyBytes sets the number of CSPRNG bytes generated per identifier.
// Must be within [MinEntropyBytes, MaxEntropyBytes].
func WithEntropyBytes(n int) Option {
	return func(c *config) {
		c.entropyBytes = n
	}
}

// WithAlphabet sets the encoding Alphabet strategy for generated tokens.
func WithAlphabet(a Alphabet) Option {
	return func(c *config) {
		c.alphabet = a
	}
}

// WithSeparator sets the single-character separator placed between prefix and token.
// Defaults to "_".
func WithSeparator(sep string) Option {
	return func(c *config) {
		c.separator = sep
	}
}

// WithReader overrides the randomness source used for deterministic testing.
func WithReader(r io.Reader) Option {
	return func(c *config) {
		if r != nil {
			c.reader = r
		}
	}
}

// Generator produces and validates prefixed public identifiers with a fixed configuration.
type Generator struct {
	entropyBytes int
	alphabet     Alphabet
	separator    string
	reader       io.Reader
	tokenLen     int
}

// NewGenerator validates opts and constructs a reusable Generator.
func NewGenerator(opts ...Option) (*Generator, error) {
	cfg := config{
		entropyBytes: DefaultEntropyBytes,
		alphabet:     AlphabetBase62,
		separator:    DefaultSeparator,
		reader:       rand.Reader,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.entropyBytes < MinEntropyBytes || cfg.entropyBytes > MaxEntropyBytes {
		return nil, ErrInvalidEntropy
	}
	if !isValidSeparator(cfg.separator) {
		return nil, ErrInvalidSeparator
	}
	tokLen, ok := encodedTokenLength(cfg.entropyBytes, cfg.alphabet)
	if !ok {
		return nil, ErrInvalidAlphabet
	}
	return &Generator{
		entropyBytes: cfg.entropyBytes,
		alphabet:     cfg.alphabet,
		separator:    cfg.separator,
		reader:       cfg.reader,
		tokenLen:     tokLen,
	}, nil
}

// New generates a prefixed identifier of the form "<prefix><sep><token>".
func (g *Generator) New(prefix string) (string, error) {
	if !isValidPrefix(prefix) {
		return "", ErrInvalidPrefix
	}
	raw := make([]byte, g.entropyBytes)
	if _, err := io.ReadFull(g.reader, raw); err != nil {
		return "", fmt.Errorf("idgen: entropy read failed: %w", err)
	}
	token := encodeToken(raw, g.alphabet, g.tokenLen)
	return prefix + g.separator + token, nil
}

// MustNew generates a prefixed identifier like New and panics on error.
func (g *Generator) MustNew(prefix string) string {
	id, err := g.New(prefix)
	if err != nil {
		panic(err)
	}
	return id
}

// Split divides id into its prefix and token components using the Generator's separator.
func (g *Generator) Split(id string) (prefix, token string, ok bool) {
	return splitWithSeparator(id, g.separator)
}

// Validate reports whether id has expectedPrefix and a token conforming to the
// Generator's configured separator, alphabet, and exact encoded length.
func (g *Generator) Validate(id, expectedPrefix string) bool {
	if !isValidPrefix(expectedPrefix) {
		return false
	}
	prefix, token, ok := splitWithSeparator(id, g.separator)
	if !ok || prefix != expectedPrefix || len(token) != g.tokenLen {
		return false
	}
	return isValidTokenForAlphabet(token, g.alphabet)
}

// New generates a one-shot prefixed identifier configured with opts.
func New(prefix string, opts ...Option) (string, error) {
	g, err := NewGenerator(opts...)
	if err != nil {
		return "", err
	}
	return g.New(prefix)
}

// MustNew generates a one-shot prefixed identifier configured with opts and panics on error.
func MustNew(prefix string, opts ...Option) string {
	id, err := New(prefix, opts...)
	if err != nil {
		panic(err)
	}
	return id
}

// Split divides a default-separator ("_") identifier into prefix and token.
func Split(id string) (prefix, token string, ok bool) {
	return splitWithSeparator(id, DefaultSeparator)
}

// Validate reports whether id uses the default separator ("_"), matches
// expectedPrefix, and has a valid URL-safe token of at least 8 characters.
func Validate(id, expectedPrefix string) bool {
	if !isValidPrefix(expectedPrefix) {
		return false
	}
	prefix, token, ok := splitWithSeparator(id, DefaultSeparator)
	if !ok || prefix != expectedPrefix || len(token) < minTokenLength {
		return false
	}
	return isValidTokenForAlphabet(token, AlphabetBase64URL)
}

func splitWithSeparator(id, sep string) (prefix, token string, ok bool) {
	prefix, token, found := strings.Cut(id, sep)
	if !found || !isValidPrefix(prefix) || token == "" {
		return "", "", false
	}
	return prefix, token, true
}

func isValidPrefix(prefix string) bool {
	if prefix == "" || len(prefix) > maxPrefixLen {
		return false
	}
	first := prefix[0]
	if !isASCIIAlpha(first) {
		return false
	}
	for i := 1; i < len(prefix); i++ {
		c := prefix[i]
		if !isASCIIAlpha(c) && !isASCIIDigit(c) {
			return false
		}
	}
	return true
}

func isValidSeparator(sep string) bool {
	if len(sep) != 1 {
		return false
	}
	c := sep[0]
	if c <= 0x20 || c >= 0x7f {
		return false
	}
	return !isASCIIAlpha(c) && !isASCIIDigit(c)
}

func isASCIIAlpha(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isASCIIDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func encodedTokenLength(entropyBytes int, a Alphabet) (int, bool) {
	switch a {
	case AlphabetBase62:
		return int(math.Ceil(float64(entropyBytes*8) / math.Log2(62))), true
	case AlphabetBase32:
		return base32LowerNoPad.EncodedLen(entropyBytes), true
	case AlphabetBase64URL:
		return base64.RawURLEncoding.EncodedLen(entropyBytes), true
	case AlphabetHex:
		return hex.EncodedLen(entropyBytes), true
	default:
		return 0, false
	}
}

func encodeToken(raw []byte, a Alphabet, width int) string {
	switch a {
	case AlphabetBase32:
		return base32LowerNoPad.EncodeToString(raw)
	case AlphabetBase64URL:
		return base64.RawURLEncoding.EncodeToString(raw)
	case AlphabetHex:
		return hex.EncodeToString(raw)
	default:
		return encodeBase62Padded(raw, width)
	}
}

func encodeBase62Padded(raw []byte, width int) string {
	out := make([]byte, width)
	for i := range out {
		out[i] = '0'
	}
	n := new(big.Int).SetBytes(raw)
	rem := new(big.Int)
	for pos := width - 1; pos >= 0 && n.Sign() > 0; pos-- {
		n.QuoRem(n, big62, rem)
		out[pos] = base62Chars[rem.Int64()]
	}
	return string(out)
}

func isValidTokenForAlphabet(token string, a Alphabet) bool {
	for i := 0; i < len(token); i++ {
		if !isValidCharForAlphabet(token[i], a) {
			return false
		}
	}
	return true
}

func isValidCharForAlphabet(c byte, a Alphabet) bool {
	switch a {
	case AlphabetBase32:
		return (c >= 'a' && c <= 'z') || (c >= '2' && c <= '7')
	case AlphabetBase64URL:
		return isASCIIAlpha(c) || isASCIIDigit(c) || c == '-' || c == '_'
	case AlphabetHex:
		return isASCIIDigit(c) || (c >= 'a' && c <= 'f')
	default:
		return isASCIIAlpha(c) || isASCIIDigit(c)
	}
}
