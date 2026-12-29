// SPDX-License-Identifier: MIT

package deltasync_test

import (
	"testing"

	"github.com/abeta-dev/go-libs/deltasync"
)

func TestMergeLWW_ResolutionTieBreakersOutgoingAndCursor(t *testing.T) {
	t.Parallel()

	local := map[string]deltasync.Record[string]{
		"keep-newer": {
			SyncID: "keep-newer", EntityType: "note", Payload: "local-v2",
			UpdatedAtMs: 200, OriginDeviceID: "dev-a",
		},
		"overwrite-older": {
			SyncID: "overwrite-older", EntityType: "note", Payload: "local-v1",
			UpdatedAtMs: 100, OriginDeviceID: "dev-a",
		},
		"dedupe-exact": {
			SyncID: "dedupe-exact", EntityType: "note", Payload: "same",
			UpdatedAtMs: 150, OriginDeviceID: "dev-b",
		},
		"tie-tombstone-inc": {
			SyncID: "tie-tombstone-inc", EntityType: "note", Payload: "alive",
			UpdatedAtMs: 300, Deleted: false, OriginDeviceID: "dev-z",
		},
		"tie-tombstone-local": {
			SyncID: "tie-tombstone-local", EntityType: "note", Payload: "",
			UpdatedAtMs: 300, Deleted: true, OriginDeviceID: "dev-a",
		},
		"tie-device-inc-wins": {
			SyncID: "tie-device-inc-wins", EntityType: "note", Payload: "from-a",
			UpdatedAtMs: 400, OriginDeviceID: "dev-a",
		},
		"tie-device-local-wins": {
			SyncID: "tie-device-local-wins", EntityType: "note", Payload: "from-z",
			UpdatedAtMs: 400, OriginDeviceID: "dev-z",
		},
		"old-before-cursor": {
			SyncID: "old-before-cursor", EntityType: "note", Payload: "old",
			UpdatedAtMs: 50, OriginDeviceID: "dev-a",
		},
	}

	incoming := []deltasync.Record[string]{
		{SyncID: "   ", EntityType: "note", Payload: "bad-id", UpdatedAtMs: 999, OriginDeviceID: "dev-b"},
		{SyncID: "bad-type", EntityType: "forbidden", Payload: "x", UpdatedAtMs: 999, OriginDeviceID: "dev-b"},
		{SyncID: "brand-new", EntityType: "note", Payload: "hello", UpdatedAtMs: 500, OriginDeviceID: "dev-b"},
		{SyncID: "keep-newer", EntityType: "note", Payload: "stale", UpdatedAtMs: 150, OriginDeviceID: "dev-b"},
		{SyncID: "overwrite-older", EntityType: "note", Payload: "inc-v2", UpdatedAtMs: 250, OriginDeviceID: "dev-b"},
		{SyncID: "dedupe-exact", EntityType: "note", Payload: "same", UpdatedAtMs: 150, OriginDeviceID: "dev-b"},
		{SyncID: "tie-tombstone-inc", EntityType: "note", Payload: "", UpdatedAtMs: 300, Deleted: true, OriginDeviceID: "dev-a"},
		{SyncID: "tie-tombstone-local", EntityType: "note", Payload: "zombie", UpdatedAtMs: 300, Deleted: false, OriginDeviceID: "dev-z"},
		{SyncID: "tie-device-inc-wins", EntityType: "note", Payload: "from-m", UpdatedAtMs: 400, OriginDeviceID: "dev-m"},
		{SyncID: "tie-device-local-wins", EntityType: "note", Payload: "from-b", UpdatedAtMs: 400, OriginDeviceID: "dev-b"},
	}

	allowed := map[string]struct{}{"note": {}}
	// Origins are set per record to exercise the device tie-breaker, as a
	// trusted relay would; the default stamps them all as "dev-b".
	res := deltasync.MergeLWW(local, incoming, "dev-b", 100, allowed, deltasync.WithStampOrigin(false))

	// Verify caller map was not mutated
	if _, mutated := local["brand-new"]; mutated {
		t.Fatal("MergeLWW must not mutate caller local map")
	}

	// Verify stats
	wantStats := deltasync.MergeStats{
		AcceptedIncoming: 4, // brand-new, overwrite-older, tie-tombstone-inc, tie-device-inc-wins
		Deduped:          1, // dedupe-exact
		KeptLocal:        3, // keep-newer, tie-tombstone-local, tie-device-local-wins
		Rejected:         2, // blank SyncID, forbidden EntityType
	}
	if res.Stats != wantStats {
		t.Fatalf("Stats = %+v, want %+v", res.Stats, wantStats)
	}

	// Verify merge winners
	if res.Merged["brand-new"].Payload != "hello" {
		t.Fatalf("brand-new mismatch: %+v", res.Merged["brand-new"])
	}
	if res.Merged["keep-newer"].Payload != "local-v2" {
		t.Fatalf("keep-newer mismatch: %+v", res.Merged["keep-newer"])
	}
	if res.Merged["overwrite-older"].Payload != "inc-v2" {
		t.Fatalf("overwrite-older mismatch: %+v", res.Merged["overwrite-older"])
	}
	if !res.Merged["tie-tombstone-inc"].Deleted {
		t.Fatal("expected incoming tombstone to win on tie")
	}
	if !res.Merged["tie-tombstone-local"].Deleted {
		t.Fatal("expected local tombstone to win on tie and block zombie resurrection")
	}
	if res.Merged["tie-device-inc-wins"].OriginDeviceID != "dev-m" {
		t.Fatalf("expected dev-m > dev-a to win: %+v", res.Merged["tie-device-inc-wins"])
	}
	if res.Merged["tie-device-local-wins"].OriginDeviceID != "dev-z" {
		t.Fatalf("expected dev-z > dev-b to win: %+v", res.Merged["tie-device-local-wins"])
	}

	// Verify NextCursorMs
	if res.NextCursorMs != 500 {
		t.Fatalf("NextCursorMs = %d, want 500", res.NextCursorMs)
	}

	// Outgoing must exclude OriginDeviceID == "dev-b" and UpdatedAtMs <= 100,
	// sorted deterministically by (UpdatedAtMs, SyncID).
	wantOutgoingIDs := []string{
		"keep-newer",            // ts 200, dev-a
		"tie-tombstone-inc",     // ts 300, dev-a
		"tie-tombstone-local",   // ts 300, dev-a
		"tie-device-inc-wins",   // ts 400, dev-m
		"tie-device-local-wins", // ts 400, dev-z
	}
	if len(res.Outgoing) != len(wantOutgoingIDs) {
		t.Fatalf("Outgoing len = %d (%+v), want %d", len(res.Outgoing), res.Outgoing, len(wantOutgoingIDs))
	}
	for i, wantID := range wantOutgoingIDs {
		if res.Outgoing[i].SyncID != wantID {
			t.Errorf("Outgoing[%d].SyncID = %q, want %q", i, res.Outgoing[i].SyncID, wantID)
		}
	}
}

func TestMergeLWW_NilAllowedTypesAndCursorFloor(t *testing.T) {
	t.Parallel()

	res := deltasync.MergeLWW[int](nil, []deltasync.Record[int]{
		{SyncID: "r1", EntityType: "any", Payload: 42, UpdatedAtMs: 50, OriginDeviceID: "dev-a"},
	}, "dev-b", 1000, nil)

	if res.Stats.AcceptedIncoming != 1 || res.NextCursorMs != 1000 || len(res.Outgoing) != 0 {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestPruneTombstones(t *testing.T) {
	t.Parallel()

	records := map[string]deltasync.Record[string]{
		"old-tombstone":   {SyncID: "old-tombstone", UpdatedAtMs: 100, Deleted: true},
		"exact-boundary":  {SyncID: "exact-boundary", UpdatedAtMs: 200, Deleted: true},
		"fresh-tombstone": {SyncID: "fresh-tombstone", UpdatedAtMs: 300, Deleted: true},
		"old-live":        {SyncID: "old-live", UpdatedAtMs: 50, Deleted: false},
	}

	pruned := deltasync.PruneTombstones(records, 200)
	if pruned != 1 {
		t.Fatalf("PruneTombstones = %d, want 1", pruned)
	}
	if _, exists := records["old-tombstone"]; exists {
		t.Fatal("expected old-tombstone to be pruned")
	}
	for _, keep := range []string{"exact-boundary", "fresh-tombstone", "old-live"} {
		if _, exists := records[keep]; !exists {
			t.Fatalf("expected %q to remain", keep)
		}
	}
}
