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
