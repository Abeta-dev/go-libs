// SPDX-License-Identifier: MIT

//go:build race

package fileguard

// raceEnabled shrinks timing-ratio inputs under the race detector, which slows
// byte-level scans by two orders of magnitude without changing their shape.
const raceEnabled = true
