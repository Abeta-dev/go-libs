// SPDX-License-Identifier: MIT

package fileguard

import (
	"bytes"
	"errors"
	"io"
	"math"
	"testing"
)

func TestCopyBoundedEntry_ExceedsRemainingAndMaxInt64(t *testing.T) {
	t.Parallel()

	if _, err := copyBoundedEntry(bytes.NewReader(make([]byte, 20)), io.Discard, "bomb.bin", 10); !errors.Is(err, ErrZipBomb) {
		t.Fatalf("copyBoundedEntry over budget err = %v, want ErrZipBomb", err)
	}
	n, err := copyBoundedEntry(bytes.NewReader([]byte("ok")), io.Discard, "ok.bin", math.MaxInt64)
	if err != nil || n != 2 {
		t.Fatalf("copyBoundedEntry(MaxInt64) = (%d, %v), want (2, nil)", n, err)
	}
}
