// SPDX-License-Identifier: MIT

// Package cacheepoch implements a zero-dependency global and per-user HTTP
// cache-invalidation epoch protocol (X-Cache-Epoch: g:<n>:u:<n> or global-only
// g:<n>), a pluggable Store port with a concurrency-safe in-memory reference
// implementation, a bounded singleflight TTL-cached Service, and fail-open
// net/http middleware.
package cacheepoch

import (
	"errors"
	"strconv"
	"strings"
)

const (
	// DefaultHeaderName is the canonical HTTP response header carrying encoded
	// global and per-user cache-invalidation epochs.
	DefaultHeaderName = "X-Cache-Epoch"

	// maxUint64Digits is the decimal length of math.MaxUint64 (18446744073709551615).
	maxUint64Digits = 20

	// maxFormattedHeaderLen is the maximum canonical byte length of
	// "g:<uint64>:u:<uint64>" (2 + 20 + 3 + 20).
	maxFormattedHeaderLen = 45
)

// ErrInvalidHeader is returned by ParseHeader when the input does not strictly
// match either the canonical "g:<uint64>:u:<uint64>" or global-only
// "g:<uint64>" wire format.
var ErrInvalidHeader = errors.New("cacheepoch: invalid cache epoch header")

// Epochs pairs the global and per-user cache-invalidation generations.
type Epochs struct {
	Global uint64
	User   uint64
}

// String returns the canonical header encoding of e ("g:<global>:u:<user>").
func (e Epochs) String() string {
	return FormatHeader(e)
}

// FormatHeader encodes global and per-user epochs into the canonical wire
// format "g:<global>:u:<user>" (for example, "g:12:u:5").
func FormatHeader(e Epochs) string {
	var buf [48]byte
	b := append(buf[:0], 'g', ':')
	b = strconv.AppendUint(b, e.Global, 10)
	b = append(b, ':', 'u', ':')
	b = strconv.AppendUint(b, e.User, 10)
	return string(b)
}

// FormatGlobalHeader encodes only the global epoch into the canonical
// global-only wire format "g:<global>" (for example, "g:12").
func FormatGlobalHeader(global uint64) string {
	var buf [24]byte
	b := append(buf[:0], 'g', ':')
	b = strconv.AppendUint(b, global, 10)
	return string(b)
}

// ParseHeader strictly parses either a canonical "g:<uint64>:u:<uint64>" or
// global-only "g:<uint64>" header value into Epochs (setting User to 0 for
// global-only headers). Any leading or trailing whitespace, sign prefix,
// leading zero on multi-digit integers, non-digit character, trailing segment,
// or uint64 overflow returns ErrInvalidHeader.
func ParseHeader(raw string) (Epochs, error) {
	if len(raw) > maxFormattedHeaderLen {
		return Epochs{}, ErrInvalidHeader
	}
	rest, ok := strings.CutPrefix(raw, "g:")
	if !ok {
		return Epochs{}, ErrInvalidHeader
	}
	globalRaw, userRaw, hasUser := strings.Cut(rest, ":u:")
	globalEpoch, ok := parseCanonicalUint64(globalRaw)
	if !ok {
		return Epochs{}, ErrInvalidHeader
	}
	if !hasUser {
		return Epochs{Global: globalEpoch}, nil
	}
	userEpoch, ok := parseCanonicalUint64(userRaw)
	if !ok {
		return Epochs{}, ErrInvalidHeader
	}
	return Epochs{Global: globalEpoch, User: userEpoch}, nil
}

func parseCanonicalUint64(s string) (uint64, bool) {
	if s == "" || len(s) > maxUint64Digits {
		return 0, false
	}
	if len(s) > 1 && s[0] == '0' {
		return 0, false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}
