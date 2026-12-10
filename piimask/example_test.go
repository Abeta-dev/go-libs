// SPDX-License-Identifier: MIT

package piimask_test

import (
	"fmt"

	"github.com/abeta-dev/go-libs/piimask"
)

func ExampleScrubOTPsAndSecrets() {
	scrubbed, count := piimask.ScrubOTPsAndSecrets("Your OTP for Rs. 500 on 2026-12-10 is 482910")
	fmt.Printf("%s (%d)\n", scrubbed, count)
	// Output:
	// Your OTP for Rs. 500 on 2026-12-10 is [REDACTED_OTP] (1)
}
