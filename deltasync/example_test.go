// SPDX-License-Identifier: MIT

package deltasync_test

import (
	"fmt"
	"time"

	"github.com/abeta-dev/go-libs/deltasync"
)

func ExampleMergeLWW() {
	local := map[string]deltasync.Record[string]{
		"item-1": {SyncID: "item-1", EntityType: "task", Payload: "draft", UpdatedAtMs: 100, OriginDeviceID: "desktop"},
	}
	incoming := []deltasync.Record[string]{
		{SyncID: "item-1", EntityType: "task", Payload: "final", UpdatedAtMs: 200, OriginDeviceID: "mobile"},
	}

	res := deltasync.MergeLWW(local, incoming, "mobile", 50, map[string]struct{}{"task": {}})
	fmt.Printf("payload=%s cursor=%d accepted=%d\n", res.Merged["item-1"].Payload, res.NextCursorMs, res.Stats.AcceptedIncoming)
	// Output:
	// payload=final cursor=200 accepted=1
}

func ExampleWithMaxClockSkew() {
	now := time.UnixMilli(1_000_000)
	incoming := []deltasync.Record[string]{
		{SyncID: "item-1", EntityType: "task", Payload: "from-the-future", UpdatedAtMs: now.Add(48 * time.Hour).UnixMilli()},
	}

	res := deltasync.MergeLWW(nil, incoming, "mobile", 0, nil,
		deltasync.WithClock(func() time.Time { return now }),
		deltasync.WithMaxClockSkew(time.Minute),
	)
	fmt.Printf("updated=%d clamped=%d\n", res.Merged["item-1"].UpdatedAtMs, res.Stats.Clamped)
	// Output:
	// updated=1060000 clamped=1
}
