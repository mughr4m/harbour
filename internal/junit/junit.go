// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Package junit reads test reports in the JUnit XML format. There is no single
// standard for it, so the reader takes what common tools write. A report comes
// from untrusted code: it shows what the tests said and proves nothing.
package junit

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/mughr4m/harbour/internal/logsafe"
)

// The limits of one report.
const (
	MaxSize    = 20 << 20
	MaxTests   = 50_000
	maxNesting = 50
	maxName    = 500
	maxMessage = 1 << 10
	maxDetails = 8 << 10
	maxCapture = maxDetails + logsafe.MaxSecret // So that no secret is cut before it is hidden.
)

// Outcome is the result of a test.
type Outcome string

// The outcomes. An error in a test counts as a failure.
const (
	Passed  Outcome = "passed"
	Failed  Outcome = "failed"
	Skipped Outcome = "skipped"
)

// Test is one test case. All text is safe to display.
type Test struct {
	Step         string  `json:"step,omitempty"`
	Group        string  `json:"group,omitempty"`
	Name         string  `json:"name"`
	Outcome      Outcome `json:"outcome"`
	File         string  `json:"file,omitempty"`
	Line         int     `json:"line,omitempty"`
	Message      string  `json:"message,omitempty"`
	Details      string  `json:"details,omitempty"`
	Milliseconds int64   `json:"milliseconds"`
}

// Parse reads a report and hides the known secrets in it.
func Parse(in io.Reader, secrets *logsafe.Secrets) ([]Test, error) {
	limited := &io.LimitedReader{R: in, N: MaxSize + 1}
	decoder := xml.NewDecoder(limited)
	p := &parser{secrets: secrets}
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) && p.root {
			return p.tests, nil
		}
		if limited.N <= 0 {
			return nil, fmt.Errorf("the report is larger than %d MB", MaxSize>>20)
		}
		if errors.Is(err, io.EOF) {
			return nil, errors.New("the report is empty or not XML")
		}
		if err != nil {
			return nil, fmt.Errorf("the report is not valid XML: %w", err)
		}
		if err := p.token(token); err != nil {
			return nil, err
		}
	}
}

type parser struct {
	secrets *logsafe.Secrets
	root    bool
	depth   int
	files   []string // The file of each open suite.
	test    *Test
	inside  int // The depth of the open test.
	capture *strings.Builder
	tests   []Test
}

func (p *parser) token(token xml.Token) error {
	switch t := token.(type) {
	case xml.Directive:
		// Document types can define entities, which can read files or grow
		// without limit. Reports do not need them.
		return errors.New("the report has a document type, which is not allowed")
	case xml.StartElement:
		return p.start(t)
	case xml.EndElement:
		p.end(t)
	case xml.CharData:
		if p.capture != nil && p.capture.Len() < maxCapture {
			p.capture.Write(t[:min(len(t), maxCapture-p.capture.Len())])
		}
	}
	return nil
}

func (p *parser) start(t xml.StartElement) error {
	name := t.Name.Local
	if !p.root {
		if name != "testsuites" && name != "testsuite" {
			return fmt.Errorf("the report starts with %q, which is not JUnit XML", p.text(name, maxName))
		}
		p.root = true
	}
	p.depth++
	if p.depth > maxNesting {
		return errors.New("the report is nested too deeply")
	}
	switch {
	case p.test == nil && (name == "testsuite" || name == "testsuites"):
		file := attribute(t, "file")
		if file == "" && len(p.files) > 0 {
			file = p.files[len(p.files)-1]
		}
		p.files = append(p.files, file)
	case p.test == nil && name == "testcase":
		if len(p.tests) >= MaxTests {
			return fmt.Errorf("the report has more than %d tests", MaxTests)
		}
		p.test, p.inside = &Test{
			Group:        p.text(attribute(t, "classname"), maxName),
			Name:         p.text(attribute(t, "name"), maxName),
			File:         attribute(t, "file"),
			Outcome:      Passed,
			Milliseconds: milliseconds(attribute(t, "time")),
		}, p.depth
		if p.test.File == "" && len(p.files) > 0 {
			p.test.File = p.files[len(p.files)-1]
		}
		p.test.File = p.text(p.test.File, maxName)
		if line, err := strconv.Atoi(attribute(t, "line")); err == nil && line > 0 {
			p.test.Line = line
		}
	case p.test != nil && p.depth == p.inside+1 && (name == "failure" || name == "error"):
		if p.test.Outcome != Failed { // The first failure is the one to show.
			p.test.Message = p.text(attribute(t, "message"), maxMessage)
			p.capture = &strings.Builder{}
		}
		p.test.Outcome = Failed
	case p.test != nil && p.depth == p.inside+1 && name == "skipped" && p.test.Outcome == Passed:
		p.test.Outcome = Skipped
		p.test.Message = p.text(attribute(t, "message"), maxMessage)
	}
	return nil
}

func (p *parser) end(t xml.EndElement) {
	switch {
	case p.test != nil && p.depth == p.inside:
		p.tests = append(p.tests, *p.test)
		p.test = nil
	case p.test != nil && p.depth == p.inside+1 && p.capture != nil:
		p.test.Details = p.lines(p.capture.String())
		if p.test.Message == "" {
			p.test.Message, _, _ = strings.Cut(p.test.Details, "\n")
		}
		p.capture = nil
	case p.test == nil && (t.Name.Local == "testsuite" || t.Name.Local == "testsuites") && len(p.files) > 0:
		p.files = p.files[:len(p.files)-1]
	}
	p.depth--
}

func attribute(t xml.StartElement, name string) string {
	for _, a := range t.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// text makes one safe line of limited length.
func (p *parser) text(value string, most int) string {
	value = logsafe.Plain(logsafe.Clean(strings.ReplaceAll(cut(value, 4*most+logsafe.MaxSecret), "\n", " ")))
	value = strings.Join(strings.Fields(p.secrets.Hide(value)), " ")
	return cut(value, most)
}

// lines makes safe lines and removes empty ones at the start and end.
func (p *parser) lines(value string) string {
	var out []string
	for line := range strings.SplitSeq(value, "\n") {
		out = append(out, strings.TrimRight(p.secrets.Hide(logsafe.Plain(logsafe.Clean(line))), " "))
	}
	return cut(strings.Trim(strings.Join(out, "\n"), "\n"), maxDetails)
}

func cut(value string, most int) string {
	if len(value) <= most {
		return value
	}
	return strings.ToValidUTF8(value[:most], "")
}

func milliseconds(value string) int64 {
	seconds, err := strconv.ParseFloat(strings.ReplaceAll(value, ",", ""), 64)
	if err != nil || math.IsNaN(seconds) || seconds < 0 || seconds > 1e7 {
		return 0
	}
	return int64(math.Round(seconds * 1000))
}
