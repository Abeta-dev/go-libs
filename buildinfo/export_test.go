// SPDX-License-Identifier: MIT

package buildinfo

import "runtime/debug"

func SetReadBuildInfoForTest(fn func() (*debug.BuildInfo, bool)) {
	readBuildInfo = fn
}

func ResetReadBuildInfoForTest() {
	readBuildInfo = debug.ReadBuildInfo
}
