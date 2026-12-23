// SPDX-License-Identifier: MIT

package phoneutil_test

import (
	"fmt"

	"github.com/abeta-dev/go-libs/phoneutil"
)

func ExampleNormalizeE164() {
	e164, err := phoneutil.NormalizeE164("098765-43210", "+91")
	fmt.Println(e164, err)

	intl, err := phoneutil.NormalizeE164("0044 (20) 7946 0958", "")
	fmt.Println(intl, err)
	// Output:
	// +919876543210 <nil>
	// +442079460958 <nil>
}

func ExampleStripPlus() {
	digits, err := phoneutil.StripPlus("+919876543210")
	fmt.Println(digits, err)
	// Output:
	// 919876543210 <nil>
}

func ExampleMask() {
	fmt.Println(phoneutil.Mask("+919876543210"))
	fmt.Println(phoneutil.Mask("+14155550199"))
	fmt.Println(phoneutil.Mask("1234"))
	// Output:
	// +91******3210
	// +1******0199
	// ****
}

func ExampleMaskPreserveLast() {
	fmt.Println(phoneutil.MaskPreserveLast("+919876543210", 4))
	fmt.Println(phoneutil.MaskPreserveLast("1234", 4))
	// Output:
	// +********3210
	// **34
}

func ExampleSplitCountryCode() {
	cc, national, ok := phoneutil.SplitCountryCode("+971501234567", "1", "44", "91", "971")
	fmt.Println(cc, national, ok)
	// Output:
	// 971 501234567 true
}
