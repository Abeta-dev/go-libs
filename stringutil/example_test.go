// SPDX-License-Identifier: MIT

package stringutil_test

import (
	"fmt"

	"github.com/abeta-dev/go-libs/stringutil"
)

func ExampleOrDefault() {
	fmt.Println(stringutil.OrDefault("", "default_value"))
	fmt.Println(stringutil.OrDefault("custom_value", "default_value"))
	// Output:
	// default_value
	// custom_value
}

func ExampleMaskEmail() {
	fmt.Println(stringutil.MaskEmail("alice.smith@example.com"))
	fmt.Println(stringutil.MaskEmail("a@example.com"))
	fmt.Println(stringutil.MaskEmail("ab@example.com"))
	// Output:
	// al*********@example.com
	// *@example.com
	// a*@example.com
}

func ExampleMaskPhone() {
	fmt.Println(stringutil.MaskPhone("+919876543210"))
	fmt.Println(stringutil.MaskPhone("1234"))
	fmt.Println(stringutil.MaskPhone("+1234"))
	// Output:
	// +********3210
	// ****
	// ****
}
