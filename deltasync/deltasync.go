// SPDX-License-Identifier: MIT

package deltasync

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"
)

// DefaultMaxClockSkew is how far into the future an incoming UpdatedAtMs may be
// (relative to the server clock) before MergeLWW clamps it.
const DefaultMaxClockSkew = 5 * time.Minute

type mergeConfig struct {
	now         func() time.Time
	maxSkew     time.Duration
	stampOrigin bool
}

// MergeOption configures MergeLWW.
type MergeOption func(*mergeConfig)

// WithMaxClockSkew sets how far ahead of the server clock an incoming UpdatedAtMs
// may be before it is clamped to server time plus d (default DefaultMaxClockSkew).
// A non-positive d disables clamping, restoring fully client-trusted timestamps.
func WithMaxClockSkew(d time.Duration) MergeOption {
	return func(c *mergeConfig) { c.maxSkew = d }
}

// WithClock overrides the server clock used for clamping (default time.Now).
// A nil now is ignored.
func WithClock(now func() time.Time) MergeOption {
	return func(c *mergeConfig) {
		if now != nil {
			c.now = now
		}
	}
}

// WithStampOrigin controls whether MergeLWW overwrites each accepted incoming
// record's OriginDeviceID with the authenticated deviceID argument, so a client
// cannot claim another device's identity to win tie-breaks or suppress echoes.
// Stamping is on by default; pass WithStampOrigin(false) only when incoming
// records are relayed from a trusted peer that already set OriginDeviceID.
// A blank or whitespace-only deviceID is never stamped.
func WithStampOrigin(stamp bool) MergeOption {
	return func(c *mergeConfig) { c.stampOrigin = stamp }
}

// Record represents a single versioned entity participating in bidirectional LWW delta sync.
type Record[T any] struct {
	SyncID         string `json:"sync_id"`
	EntityType     string `json:"entity_type"`
	Payload        T      `json:"payload"`
	UpdatedAtMs    int64  `json:"updated_at_ms"`
	Deleted        bool   `json:"deleted"`
	OriginDeviceID string `json:"origin_device_id"`
}

// MergeStats summarizes the disposition of incoming records during MergeLWW.
type MergeStats struct {
	AcceptedIncoming int `json:"accepted_incoming"`
	Deduped          int `json:"deduped"`
	KeptLocal        int `json:"kept_local"`
	Rejected         int `json:"rejected"`
	// Clamped counts incoming records whose UpdatedAtMs was further in the future
	// than the allowed clock skew and was clamped to server time plus that skew.
	Clamped int `json:"clamped"`
}

// MergeResult holds the merged record state, deterministic outgoing delta records
// for the syncing peer, the advanced cursor timestamp, and merge statistics.
type MergeResult[T any] struct {
	Merged       map[string]Record[T] `json:"merged"`
	Outgoing     []Record[T]          `json:"outgoing"`
	NextCursorMs int64                `json:"next_cursor_ms"`
	Stats        MergeStats           `json:"stats"`
}

const (
	conflictKeepLocal = -1
	conflictDeduped   = 0
	conflictAcceptInc = 1
)

// MergeLWW merges incoming records into a cloned copy of local using deterministic
// Last-Write-Wins conflict resolution without mutating the caller's local map:
//
//   - Incoming records with an empty SyncID or an EntityType not present in
//     allowedTypes (when allowedTypes is non-empty) are rejected.
//   - Higher UpdatedAtMs wins.
//   - On an exact UpdatedAtMs tie: identical (Deleted, OriginDeviceID) is deduped;
//     otherwise Deleted == true wins (preventing zombie resurrection);
//     otherwise the lexicographically higher OriginDeviceID wins.
//   - Outgoing contains all merged records with UpdatedAtMs > sinceCursorMs and
//     OriginDeviceID != deviceID, deterministically sorted by (UpdatedAtMs, SyncID).
//   - NextCursorMs is the maximum UpdatedAtMs across the merged state and sinceCursorMs.
//
// Incoming UpdatedAtMs values more than DefaultMaxClockSkew ahead of the server clock
// are clamped to server time plus that skew (counted in Stats.Clamped), so one client
// with a far-future clock cannot win every conflict or push NextCursorMs past what
// other devices will ever request. Tune with WithMaxClockSkew and WithClock.
// Each accepted record's OriginDeviceID is set server-side from deviceID by
// default; WithStampOrigin(false) keeps the client-supplied value.
func MergeLWW[T any](
	local map[string]Record[T],
	incoming []Record[T],
	deviceID string,
	sinceCursorMs int64,
	allowedTypes map[string]struct{},
	opts ...MergeOption,
) MergeResult[T] {
	norm := newNormalizer(deviceID, opts)

	merged := make(map[string]Record[T], len(local)+len(incoming))
	maps.Copy(merged, local)

	var stats MergeStats
	for _, inc := range incoming {
		if !isValidIncoming(inc, allowedTypes) {
			stats.Rejected++
			continue
		}
		if norm.apply(&inc.UpdatedAtMs, &inc.OriginDeviceID) {
			stats.Clamped++
		}

		existing, exists := merged[inc.SyncID]
		if !exists {
			merged[inc.SyncID] = inc
			stats.AcceptedIncoming++
			continue
		}

		switch resolveConflict(existing, inc) {
		case conflictAcceptInc:
			merged[inc.SyncID] = inc
			stats.AcceptedIncoming++
		case conflictDeduped:
			stats.Deduped++
		default:
			stats.KeptLocal++
		}
	}

	nextCursorMs := sinceCursorMs
	outgoing := make([]Record[T], 0)
	for _, rec := range merged {
		if rec.UpdatedAtMs > nextCursorMs {
			nextCursorMs = rec.UpdatedAtMs
		}
		if rec.UpdatedAtMs > sinceCursorMs && rec.OriginDeviceID != deviceID {
			outgoing = append(outgoing, rec)
		}
	}

	slices.SortFunc(outgoing, func(a, b Record[T]) int {
		if c := cmp.Compare(a.UpdatedAtMs, b.UpdatedAtMs); c != 0 {
			return c
		}
		return cmp.Compare(a.SyncID, b.SyncID)
	})

	return MergeResult[T]{
		Merged:       merged,
		Outgoing:     outgoing,
		NextCursorMs: nextCursorMs,
		Stats:        stats,
	}
}

// normalizer applies the server-side timestamp clamp and origin stamping.
type normalizer struct {
	deviceID       string
	maxUpdatedAtMs int64
	clamp          bool
	stampOrigin    bool
}

func newNormalizer(deviceID string, opts []MergeOption) normalizer {
	cfg := mergeConfig{now: time.Now, maxSkew: DefaultMaxClockSkew, stampOrigin: true}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	// A blank deviceID can't identify the caller, so stamping it would wipe
	// every incoming origin to "" (losing every tie-break and dropping the
	// accepted records from Outgoing). Keep the incoming value instead, as the
	// kmp sync engine does.
	stamp := cfg.stampOrigin && strings.TrimSpace(deviceID) != ""
	n := normalizer{deviceID: deviceID, clamp: cfg.maxSkew > 0, stampOrigin: stamp}
	if n.clamp {
		n.maxUpdatedAtMs = cfg.now().Add(cfg.maxSkew).UnixMilli()
	}
	return n
}

// apply normalizes one incoming record's fields and reports whether its
// timestamp was clamped.
func (n normalizer) apply(updatedAtMs *int64, origin *string) bool {
	if n.stampOrigin {
		*origin = n.deviceID
	}
	if n.clamp && *updatedAtMs > n.maxUpdatedAtMs {
		*updatedAtMs = n.maxUpdatedAtMs
		return true
	}
	return false
}

func isValidIncoming[T any](inc Record[T], allowedTypes map[string]struct{}) bool {
	if strings.TrimSpace(inc.SyncID) == "" {
		return false
	}
	if len(allowedTypes) > 0 {
		if _, ok := allowedTypes[inc.EntityType]; !ok {
			return false
		}
	}
	return true
}

func resolveConflict[T any](existing, incoming Record[T]) int {
	if incoming.UpdatedAtMs > existing.UpdatedAtMs {
		return conflictAcceptInc
	}
	if incoming.UpdatedAtMs < existing.UpdatedAtMs {
		return conflictKeepLocal
	}
	if incoming.Deleted == existing.Deleted && incoming.OriginDeviceID == existing.OriginDeviceID {
		return conflictDeduped
	}
	if incoming.Deleted != existing.Deleted {
		if incoming.Deleted {
			return conflictAcceptInc
		}
		return conflictKeepLocal
	}
	if incoming.OriginDeviceID > existing.OriginDeviceID {
		return conflictAcceptInc
	}
	return conflictKeepLocal
}

// PruneTombstones deletes all tombstoned (Deleted == true) records from records
// whose UpdatedAtMs is strictly less than olderThanMs and returns the number
// of removed entries.
func PruneTombstones[T any](records map[string]Record[T], olderThanMs int64) int {
	pruned := 0
	for id, rec := range records {
		if rec.Deleted && rec.UpdatedAtMs < olderThanMs {
			delete(records, id)
			pruned++
		}
	}
	return pruned
}
