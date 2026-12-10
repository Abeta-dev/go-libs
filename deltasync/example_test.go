// SPDX-License-Identifier: MIT

package deltasync_test

import (
	"fmt"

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
