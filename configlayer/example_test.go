// SPDX-License-Identifier: MIT

package configlayer_test

import (
	"fmt"

	"github.com/abeta-dev/go-libs/configlayer"
)

func ExampleResolveInt() {
	orgLimit := 100
	teamLimit := 250
	res := configlayer.ResolveInt(
		configlayer.IntRule{
			Key:     "max_concurrency",
			Default: 50,
			Min:     1,
			Max:     500,
			Policy:  configlayer.PolicyMostRestrictiveMin,
		},
		configlayer.Layer[int]{Name: "org", Value: &orgLimit},
		configlayer.Layer[int]{Name: "team", Value: &teamLimit},
	)
	fmt.Println(res.Value, res.WinningLayer, res.Clamped)
	// Output:
	// 100 org false
}

func ExampleResolveInt64() {
	globalCap := int64(0) // unlimited
	orgCap := int64(500_000)
	teamCap := int64(250_000)
	userRelax := int64(0) // cannot relax an established positive cap
	res := configlayer.ResolveInt64(
		configlayer.Int64Rule{
			Key:     "max_budget_minor",
			Default: 0,
			Policy:  configlayer.PolicyPositiveCap,
		},
		configlayer.Layer[int64]{Name: "global", Value: &globalCap},
		configlayer.Layer[int64]{Name: "org", Value: &orgCap},
		configlayer.Layer[int64]{Name: "team", Value: &teamCap},
		configlayer.Layer[int64]{Name: "user", Value: &userRelax},
	)
	fmt.Println(res.Value, res.WinningLayer, res.Clamped)
	// Output:
	// 250000 team false
}
