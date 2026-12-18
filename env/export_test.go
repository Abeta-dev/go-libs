// SPDX-License-Identifier: MIT

package env

import "os"

func SetOSSetenvForTest(fn func(key, value string) error) {
	osSetenv = fn
}

func ResetOSSetenvForTest() {
	osSetenv = os.Setenv
}

func SetMaxDotEnvBytesForTest(n int64) {
	maxDotEnvTotalBytes = n
}

func ResetMaxDotEnvBytesForTest() {
	maxDotEnvTotalBytes = 16 << 20
}
