// SPDX-License-Identifier: MIT

package urlguard_test

import (
	"fmt"
	"net/netip"

	"github.com/abeta-dev/go-libs/urlguard"
)

func ExampleClean() {
	fmt.Println(urlguard.Clean("HTTPS://API.Example.COM/v1/hooks"))
	fmt.Println(urlguard.Clean("http://169.254.169.254/latest/meta-data/") == "")
	fmt.Println(urlguard.IsBlockedIP(netip.MustParseAddr("::ffff:127.0.0.1")))
	// Output:
	// https://api.example.com/v1/hooks
	// true
	// true
}
