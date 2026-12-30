// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package example

import (
	"os"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestAModuleWasDownloaded(t *testing.T) {
	if !cmp.Equal([]int{1}, []int{1}) || os.Getenv("BROKEN") != "" {
		t.Fail()
	}
}
