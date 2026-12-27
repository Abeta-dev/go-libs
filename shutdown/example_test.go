// SPDX-License-Identifier: MIT

package shutdown_test

import (
	"context"
	"fmt"
	"time"

	"github.com/abeta-dev/go-libs/shutdown"
)

func ExampleManager() {
	mgr := shutdown.New(500 * time.Millisecond)

	// Stop taking requests first, then drain workers, then close shared resources.
	mgr.RegisterPhase(shutdown.PhaseResources, "database", func(ctx context.Context) error {
		fmt.Println("3. database closed")
		return nil
	})
	mgr.Register("workerpool", func(ctx context.Context) error {
		fmt.Println("2. workers drained")
		return nil
	})
	mgr.RegisterPhase(shutdown.PhaseIngress, "http", func(ctx context.Context) error {
		fmt.Println("1. http server stopped")
		return nil
	})

	if err := mgr.Execute(context.Background()); err != nil {
		fmt.Println("shutdown error:", err)
	}
	// Output:
	// 1. http server stopped
	// 2. workers drained
	// 3. database closed
}
