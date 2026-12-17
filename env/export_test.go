// SPDX-License-Identifier: MIT

package env

import "os"

func SetOSSetenvForTest(fn func(key, value string) error) {
	osSetenv = fn
}

func ResetOSSetenvForTest() {
	osSetenv = os.Setenv
}
