// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package pick

import "testing"

func TestMatch(t *testing.T) {
	for _, test := range []struct {
		pattern, name string
		want          bool
	}{
		{"dist", "dist/a/b.txt", true},
		{"dist", "dist", true},
		{"dist", "distance/a", false},
		{"dist/*.whl", "dist/a.whl", true},
		{"dist/*.whl", "dist/sub/a.whl", false},
		{"dist/*.whl", "dist/a.whl.txt", false},
		{"**/junit.xml", "junit.xml", true},
		{"**/junit.xml", "a/b/junit.xml", true},
		{"**/junit.xml", "a/b/my-junit.xml", false},
		{"packages/**/report-?.xml", "packages/a/b/report-1.xml", true},
		{"packages/**/report-?.xml", "report-1.xml", false},
		{"**/build/**/x", "a/build/b/c/x", true},
		{".", "anything/at/all", true},
	} {
		if got := Match(test.pattern, test.name); got != test.want {
			t.Errorf("%s covers %s: %v", test.pattern, test.name, got)
		}
	}
}

func TestCheckAndStart(t *testing.T) {
	for _, bad := range []string{"", "/etc", "..", "../a", "a/../../b", `a\b`, "**/**/**/a", "a**/b", "a/[b"} {
		if Check(bad) == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	for pattern, start := range map[string]string{"dist": "dist", "dist/*.whl": "dist", "*.xml": ".", "a/b/**/c": "a/b", "a/b.txt": "a/b.txt"} {
		if err := Check(pattern); err != nil {
			t.Errorf("%q: %v", pattern, err)
		}
		if got := Start(pattern); got != start {
			t.Errorf("%q starts at %q, want %q", pattern, got, start)
		}
	}
}
