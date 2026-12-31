// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package junit

import (
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/mughr4m/harbour/internal/logsafe"
)

func TestParse(t *testing.T) {
	tests, err := Parse(strings.NewReader(`<?xml version="1.0" encoding="UTF-8"?>
<testsuites>
  <testsuite name="outer" file="tests/a.py">
    <testcase classname="A" name="one" time="0.25"/>
    <testcase classname="A" name="two" file="b.py" line="12" time="1,000.5">
      <failure message="expected 1&#10;got 2&#x9b;&#x202e;" type="AssertionError">line 1
line 2
</failure>
      <system-out>&lt;failure&gt;</system-out>
    </testcase>
    <testsuite name="inner">
      <testcase name="three"><skipped message="later"/></testcase>
      <testcase name="four"><error>first line
second</error><failure message="after it"/></testcase>
    </testsuite>
    <testcase name="five"><system-out><failure/></system-out></testcase>
  </testsuite>
  <testsuite name="other"><testcase name="six"/></testsuite>
</testsuites>`), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []Test{
		{Group: "A", Name: "one", Outcome: Passed, File: "tests/a.py", Milliseconds: 250},
		{Group: "A", Name: "two", Outcome: Failed, File: "b.py", Line: 12, Message: "expected 1 got 2", Details: "line 1\nline 2", Milliseconds: 1000500},
		{Name: "three", Outcome: Skipped, File: "tests/a.py", Message: "later"},
		{Name: "four", Outcome: Failed, File: "tests/a.py", Message: "first line", Details: "first line\nsecond"},
		{Name: "five", Outcome: Passed, File: "tests/a.py"},
		{Name: "six", Outcome: Passed},
	}
	if len(tests) != len(want) {
		t.Fatalf("%d tests: %+v", len(tests), tests)
	}
	for i := range want {
		if tests[i] != want[i] {
			t.Errorf("got  %+v\nwant %+v", tests[i], want[i])
		}
	}
}

func TestRefusedReports(t *testing.T) {
	for name, test := range map[string]struct {
		in   io.Reader
		want string
	}{
		"empty":           {strings.NewReader(""), "empty"},
		"not XML":         {strings.NewReader("ok 1"), "not XML"},
		"cut":             {strings.NewReader("<testsuite><testcase name='a'>"), "not valid XML"},
		"other XML":       {strings.NewReader("<html></html>"), "not JUnit"},
		"outside entity":  {strings.NewReader(`<!DOCTYPE a [<!ENTITY x SYSTEM "file:///etc/passwd">]><testsuite><testcase name="&x;"/></testsuite>`), "document type"},
		"unknown entity":  {strings.NewReader(`<testsuite><testcase name="&x;"/></testsuite>`), "not valid XML"},
		"deep nesting":    {strings.NewReader("<testsuite>" + strings.Repeat("<a>", 1_000_000)), "nested too deeply"},
		"too many tests":  {strings.NewReader("<testsuite>" + strings.Repeat("<testcase/>", MaxTests+1)), "more than 50000"},
		"endless text":    {io.MultiReader(strings.NewReader("<testsuite><system-out>"), endless{}), "larger than"},
		"endless element": {io.MultiReader(strings.NewReader("<testsuite "), endless{}), "larger than"},
	} {
		t.Run(name, func(t *testing.T) {
			in := &counted{Reader: test.in}
			_, err := Parse(in, nil)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("%v", err)
			}
			if in.bytes > MaxSize+1 {
				t.Errorf("%d bytes were read", in.bytes)
			}
		})
	}
}

type counted struct {
	io.Reader
	bytes int
}

func (c *counted) Read(data []byte) (int, error) {
	n, err := c.Reader.Read(data)
	c.bytes += n
	return n, err
}

type endless struct{}

func (endless) Read(data []byte) (int, error) {
	for i := range data {
		data[i] = 'a'
	}
	return len(data), nil
}

func FuzzParse(f *testing.F) {
	f.Add(`<testsuites><testsuite><testcase name="a"><failure/></testcase></testsuite></testsuites>`)
	f.Fuzz(func(t *testing.T, in string) {
		tests, err := Parse(strings.NewReader(in), nil)
		if err != nil {
			return
		}
		for _, test := range tests {
			if strings.ContainsRune(fmt.Sprintf("%s%s%s%s%s", test.Name, test.Group, test.File, test.Message, test.Details), '\x1b') {
				t.Fatalf("a control code was kept: %+v", test)
			}
		}
	})
}

func TestParseHidesSecrets(t *testing.T) {
	const value = "s3cret-value-of-a-key"
	filler := strings.Repeat("x", maxDetails-len(value)/2)
	in := `<testsuite file="` + value + `.go"><testcase classname="` + value + `" name="login ` + value + `"><failure message="got ` + value + `">` +
		filler + value + `</failure></testcase><testcase name="b"><skipped message="` + value + `"/></testcase></testsuite>`
	tests, err := Parse(strings.NewReader(in), logsafe.NewSecrets([]string{value}))
	if err != nil || len(tests) != 2 {
		t.Fatal(tests, err)
	}
	for _, test := range tests {
		if text := fmt.Sprintf("%+v", test); strings.Contains(text, value[:8]) || !strings.Contains(text, "[hidden") {
			t.Errorf("%.300s ... %s", text, text[max(0, len(text)-60):])
		}
	}
}
