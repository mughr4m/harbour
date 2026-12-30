// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package logsafe

import (
	"strings"
	"testing"
)

func TestHide(t *testing.T) {
	s := NewSecrets([]string{"password-one", "password-one-and-more", "more-and-other", "zzzzzzzz", "a-long-secret-value", "caf\u00e9-secret", ""})
	for in, want := range map[string]string{
		"nothing here":                    "nothing here",
		"":                                "",
		"x=password-one":                  "x=[hidden]",
		"password-one,password-one":       "[hidden],[hidden]",
		"password-one-and-more!":          "[hidden]!",
		"password-one-and-more-and-other": "[hidden]",
		"zzzzzzzzzzzz":                    "[hidden]",
		"caf\u00e9-secret caf\u00e9":      "[hidden] caf\u00e9",
		"it is a-long-secret-va":          "it is [hidden]",
		"it is a-long-se":                 "it is a-long-se",
		"a-long-secret-va and more":       "a-long-secret-va and more",
	} {
		if got := s.Hide(in); got != want {
			t.Errorf("%q became %q, want %q", in, got, want)
		}
	}
	var none *Secrets
	if none.Hide("password-one") != "password-one" {
		t.Error("nothing is known, so nothing is hidden")
	}
}

func TestHideInAStream(t *testing.T) {
	const value = "Zx9-secret-secret-Zx9"
	secrets := NewSecrets([]string{value, "secret-Zx9-and-more"})
	for _, before := range []int{0, 5, MaxLine - len(value) - 1, MaxLine - len(value), MaxLine - 10, MaxLine - 1, MaxLine, 2*MaxLine - 10} {
		for _, piece := range []int{1, 7, 1 << 20} {
			var lines []string
			s := NewSplitter(secrets, func(line string) { lines = append(lines, line) })
			text := strings.Repeat(".", before) + value + strings.Repeat(".", 30) + "\n\x1b[31m" + value + "\x1b[0m\r\n" + value
			for len(text) > 0 {
				n := min(piece, len(text))
				_, _ = s.Write([]byte(text[:n]))
				text = text[n:]
			}
			_ = s.Close()
			all := strings.Join(lines, "")
			if strings.Contains(all, "secret") || strings.Contains(all, "Zx9") || strings.Count(all, hidden) != 3 || strings.Count(all, ".") != before+30 {
				t.Errorf("after %d bytes, in pieces of %d: %d hidden, %d dots", before, piece, strings.Count(all, hidden), strings.Count(all, "."))
			}
		}
	}
}

func TestVeryLongSecret(t *testing.T) {
	value := ""
	for i := range 3 * MaxSecret / 4 {
		value += string(rune('a'+i%23)) + string(rune('A'+i%19))
	}
	var lines []string
	s := NewSplitter(NewSecrets([]string{value}), func(line string) { lines = append(lines, line) })
	_, _ = s.Write([]byte(strings.Repeat(".", MaxLine-100) + value + "\n"))
	if all := strings.Trim(strings.Join(lines, ""), "."); all == "" || strings.ReplaceAll(all, hidden, "") != "" {
		t.Errorf("%.200s", all)
	}
}
