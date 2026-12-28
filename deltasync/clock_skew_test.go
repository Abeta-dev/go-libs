// SPDX-License-Identifier: MIT

package deltasync_test

import (
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/deltasync"
)

func fixedClock(ms int64) func() time.Time {
	return func() time.Time { return time.UnixMilli(ms) }
}

func TestMergeLWW_ClampsFarFutureTimestamps(t *testing.T) {
	t.Parallel()

	const nowMs = int64(1_000_000_000)
	skew := time.Minute
	limit := nowMs + skew.Milliseconds()

	local := map[string]deltasync.Record[string]{
		"a": {SyncID: "a", EntityType: "note", Payload: "honest", UpdatedAtMs: nowMs - 10, OriginDeviceID: "dev-a"},
	}
	incoming := []deltasync.Record[string]{
		{SyncID: "a", EntityType: "note", Payload: "future", UpdatedAtMs: nowMs + 365*24*3600*1000, OriginDeviceID: "dev-evil"},
		{SyncID: "b", EntityType: "note", Payload: "within", UpdatedAtMs: nowMs + 1000, OriginDeviceID: "dev-b"},
	}

	res := deltasync.MergeLWW(local, incoming, "dev-evil", 0, nil,
		deltasync.WithClock(fixedClock(nowMs)), deltasync.WithMaxClockSkew(skew))

	if res.Stats.Clamped != 1 {
		t.Fatalf("Clamped = %d, want 1", res.Stats.Clamped)
	}
	if got := res.Merged["a"].UpdatedAtMs; got != limit {
		t.Fatalf("a.UpdatedAtMs = %d, want clamped %d", got, limit)
	}
	if got := res.Merged["b"].UpdatedAtMs; got != nowMs+1000 {
		t.Fatalf("b.UpdatedAtMs = %d, want unchanged", got)
	}
	if res.NextCursorMs != limit {
		t.Fatalf("NextCursorMs = %d, want %d (not the far-future value)", res.NextCursorMs, limit)
	}

	// A later honest edit from another device (after the clamp window) now wins.
	later := []deltasync.Record[string]{
		{SyncID: "a", EntityType: "note", Payload: "fixed", UpdatedAtMs: limit + 1, OriginDeviceID: "dev-a"},
	}
	res2 := deltasync.MergeLWW(res.Merged, later, "dev-a", 0, nil, deltasync.WithClock(fixedClock(limit+5)))
	if got := res2.Merged["a"].Payload; got != "fixed" {
		t.Fatalf("payload = %q, want later honest edit to win", got)
	}
}

func TestMergeLWW_DefaultSkewAndDisable(t *testing.T) {
	t.Parallel()

	far := time.Now().Add(24 * time.Hour).UnixMilli()
	in := []deltasync.Record[string]{{SyncID: "x", EntityType: "note", Payload: "p", UpdatedAtMs: far}}

	res := deltasync.MergeLWW(nil, in, "dev", 0, nil, nil, deltasync.WithClock(nil))
	if res.Stats.Clamped != 1 || res.Merged["x"].UpdatedAtMs >= far {
		t.Fatalf("default skew did not clamp: %+v", res.Stats)
	}
	if res.Merged["x"].UpdatedAtMs > time.Now().Add(deltasync.DefaultMaxClockSkew).UnixMilli() {
		t.Fatalf("clamped value exceeds now+DefaultMaxClockSkew")
	}

	off := deltasync.MergeLWW(nil, in, "dev", 0, nil, deltasync.WithMaxClockSkew(0))
	if off.Stats.Clamped != 0 || off.Merged["x"].UpdatedAtMs != far {
		t.Fatalf("WithMaxClockSkew(0) should disable clamping: %+v", off.Stats)
	}
}

func TestMergeLWW_StampOrigin(t *testing.T) {
	t.Parallel()

	in := []deltasync.Record[string]{{SyncID: "s", EntityType: "note", Payload: "p", UpdatedAtMs: 10, OriginDeviceID: "spoofed"}}

	res := deltasync.MergeLWW(nil, in, "dev-real", 0, nil, deltasync.WithStampOrigin(true))
	if got := res.Merged["s"].OriginDeviceID; got != "dev-real" {
		t.Fatalf("OriginDeviceID = %q, want dev-real", got)
	}
	if len(res.Outgoing) != 0 {
		t.Fatalf("stamped record should not echo back to its own device, got %d", len(res.Outgoing))
	}

	def := deltasync.MergeLWW(nil, in, "dev-real", 0, nil)
	if got := def.Merged["s"].OriginDeviceID; got != "dev-real" {
		t.Fatalf("default should stamp OriginDeviceID server-side, got %q", got)
	}

	keep := deltasync.MergeLWW(nil, in, "dev-real", 0, nil, deltasync.WithStampOrigin(false))
	if got := keep.Merged["s"].OriginDeviceID; got != "spoofed" {
		t.Fatalf("WithStampOrigin(false) should keep client OriginDeviceID, got %q", got)
	}
}

func TestMergeLWW_StampOriginDefeatsTieBreakSpoofing(t *testing.T) {
	t.Parallel()

	local := map[string]deltasync.Record[string]{
		"s": {SyncID: "s", EntityType: "note", Payload: "local", UpdatedAtMs: 10, OriginDeviceID: "dev-m"},
	}
	// Same timestamp, and a forged origin that sorts above every real device.
	in := []deltasync.Record[string]{{SyncID: "s", EntityType: "note", Payload: "forged", UpdatedAtMs: 10, OriginDeviceID: "zzz"}}

	def := deltasync.MergeLWW(local, in, "dev-a", 0, nil)
	if got := def.Merged["s"].Payload; got != "local" {
		t.Fatalf("default merge let a forged origin win the tie-break: payload %q", got)
	}

	trusted := deltasync.MergeLWW(local, in, "dev-a", 0, nil, deltasync.WithStampOrigin(false))
	if got := trusted.Merged["s"].Payload; got != "forged" {
		t.Fatalf("WithStampOrigin(false) should keep the relayed origin, payload %q", got)
	}
}

func TestMergeLWW_StampOriginOnTombstone(t *testing.T) {
	t.Parallel()

	in := []deltasync.Record[string]{{SyncID: "t", EntityType: "note", UpdatedAtMs: 20, Deleted: true, OriginDeviceID: "spoofed"}}
	res := deltasync.MergeLWW(nil, in, "dev-real", 0, nil)
	got := res.Merged["t"]
	if !got.Deleted || got.OriginDeviceID != "dev-real" {
		t.Fatalf("tombstone = %+v, want Deleted with OriginDeviceID dev-real", got)
	}
	if len(res.Outgoing) != 0 {
		t.Fatalf("stamped tombstone should not echo back to its own device, got %d", len(res.Outgoing))
	}
}

func TestMergeLWW_BlankDeviceIDIsNotStamped(t *testing.T) {
	t.Parallel()

	for _, deviceID := range []string{"", "   ", "\t"} {
		in := []deltasync.Record[string]{{SyncID: "b", EntityType: "note", Payload: "p", UpdatedAtMs: 5, OriginDeviceID: "dev-x"}}
		res := deltasync.MergeLWW(nil, in, deviceID, 0, nil)
		if got := res.Merged["b"].OriginDeviceID; got != "dev-x" {
			t.Fatalf("deviceID %q: OriginDeviceID = %q, want dev-x kept", deviceID, got)
		}
		if len(res.Outgoing) != 1 {
			t.Fatalf("deviceID %q: accepted record missing from Outgoing (%d)", deviceID, len(res.Outgoing))
		}
	}
}

func TestMergeLWW_StampOriginDoesNotMutateIncoming(t *testing.T) {
	t.Parallel()

	in := []deltasync.Record[string]{{SyncID: "m", EntityType: "note", Payload: "p", UpdatedAtMs: 1, OriginDeviceID: "spoofed"}}
	_ = deltasync.MergeLWW(nil, in, "dev-real", 0, nil)
	if in[0].OriginDeviceID != "spoofed" {
		t.Fatalf("MergeLWW changed the caller's incoming slice: %q", in[0].OriginDeviceID)
	}
}
