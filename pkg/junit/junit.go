// Package junit reads JUnit XML, which most test tools can write. There is no one schema for it,
// so the parser takes the parts tools agree on and ignores the rest.
package junit

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	StatusPassed  = "passed"
	StatusFailed  = "failed" // an assertion did not hold
	StatusError   = "error"  // the test broke before it could tell
	StatusSkipped = "skipped"
)

// Result is one test case.
type Result struct {
	Suite      string `json:"suite,omitempty"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	DurationMs int64  `json:"durationMs,omitempty"`
	Message    string `json:"message,omitempty"`
	Output     string `json:"output,omitempty"`
}

// Report is the test cases of one or more files.
type Report struct {
	Results []Result
	// Passed, Failed (errors included) and Skipped count every test, also after Fit left some out.
	Passed, Failed, Skipped int
	Duration                time.Duration
	// StartedAt is the earliest time a suite reported, or zero when none did.
	StartedAt time.Time
}

type xmlSuite struct {
	Name      string     `xml:"name,attr"`
	Time      string     `xml:"time,attr"`
	Timestamp string     `xml:"timestamp,attr"`
	Suites    []xmlSuite `xml:"testsuite"`
	Cases     []xmlCase  `xml:"testcase"`
}

type xmlCase struct {
	Name      string       `xml:"name,attr"`
	Classname string       `xml:"classname,attr"`
	Time      string       `xml:"time,attr"`
	Status    string       `xml:"status,attr"`
	Failures  []xmlProblem `xml:"failure"`
	Errors    []xmlProblem `xml:"error"`
	Skipped   []xmlProblem `xml:"skipped"`
	SystemOut []string     `xml:"system-out"`
	SystemErr []string     `xml:"system-err"`
}

type xmlProblem struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Text    string `xml:",chardata"`
}

// ParseFiles reads the files into one report. Any file that cannot be read fails the whole
// report: leaving it out could turn a failed run into a passed one.
func ParseFiles(paths []string) (*Report, error) {
	report := &Report{}
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if err := report.add(raw); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	return report, nil
}

func (r *Report) add(raw []byte) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return errors.New("the file is empty; did the test run finish?")
	}
	dec := xml.NewDecoder(bytes.NewReader(clean(raw)))
	dec.CharsetReader = charsetReader

	root, err := rootElement(dec)
	if err != nil {
		return notXML(err)
	}
	if root.Name.Local != "testsuites" && root.Name.Local != "testsuite" {
		return fmt.Errorf("not a JUnit report: the root element is <%s>, not <testsuites> or <testsuite>", root.Name.Local)
	}
	var suite xmlSuite
	if err := dec.DecodeElement(&suite, &root); err != nil {
		return notXML(err)
	}
	// The rest of the file must be readable too, or it was cut short or written twice.
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return notXML(err)
		}
		if el, ok := tok.(xml.StartElement); ok {
			return fmt.Errorf("not a JUnit report: a second root element <%s>", el.Name.Local)
		}
	}

	if root.Name.Local == "testsuites" {
		// Its name is the tool's ("jest tests"), which says nothing about the test.
		suite.Name = ""
	}
	r.Duration += r.addSuite(suite, nil)
	return nil
}

func rootElement(dec *xml.Decoder) (xml.StartElement, error) {
	for {
		tok, err := dec.Token()
		if err != nil {
			return xml.StartElement{}, err
		}
		if el, ok := tok.(xml.StartElement); ok {
			return el, nil
		}
	}
}

func notXML(err error) error {
	if errors.Is(err, io.EOF) {
		return errors.New("not a JUnit report: no XML element found")
	}
	return fmt.Errorf("not valid XML, it may have been cut short: %w", err)
}

// addSuite adds a suite and those inside it, and returns how long it took: the time it reports,
// or else that of its parts.
func (r *Report) addSuite(s xmlSuite, parents []string) time.Duration {
	path := parents
	if name := strings.TrimSpace(s.Name); name != "" && (len(parents) == 0 || parents[len(parents)-1] != name) {
		path = append(parents[:len(parents):len(parents)], name)
	}
	if at, ok := parseTimestamp(s.Timestamp); ok && (r.StartedAt.IsZero() || at.Before(r.StartedAt)) {
		r.StartedAt = at
	}
	var parts time.Duration
	for _, c := range s.Cases {
		result := c.result(path)
		switch result.Status {
		case StatusPassed:
			r.Passed++
		case StatusSkipped:
			r.Skipped++
		default:
			r.Failed++
		}
		r.Results = append(r.Results, result)
		parts += time.Duration(result.DurationMs) * time.Millisecond
	}
	for _, inner := range s.Suites {
		parts += r.addSuite(inner, path)
	}
	if own := parseSeconds(s.Time); own > 0 {
		return own
	}
	return parts
}

func (c xmlCase) result(path []string) Result {
	class := strings.TrimSpace(c.Classname)
	name := strings.TrimSpace(c.Name)
	if name == "" {
		name = class
	}
	if name == "" {
		name = "(unnamed test)"
	}
	if class != "" && class != name && (len(path) == 0 || path[len(path)-1] != class) {
		path = append(path[:len(path):len(path)], class)
	}
	res := Result{
		Suite:      strings.Join(path, " › "),
		Name:       name,
		Status:     StatusPassed,
		DurationMs: parseSeconds(c.Time).Milliseconds(),
	}
	var problems []xmlProblem
	switch {
	case len(c.Errors) > 0:
		res.Status, problems = StatusError, append(c.Errors, c.Failures...)
	case len(c.Failures) > 0:
		res.Status, problems = StatusFailed, c.Failures
	case len(c.Skipped) > 0, c.Status == "notrun": // GoogleTest's word for a disabled test
		res.Status, problems = StatusSkipped, c.Skipped
	default:
		// What a passed test printed is not worth its size.
		return res
	}
	var output []string
	for _, p := range problems {
		text := strings.TrimSpace(p.Text)
		if res.Message == "" {
			res.Message = strings.TrimSpace(p.Message)
			if res.Message == "" {
				res.Message, _, _ = strings.Cut(text, "\n")
			}
			if res.Message == "" {
				res.Message = strings.TrimSpace(p.Type)
			}
		}
		if text != "" && text != res.Message {
			output = append(output, text)
		}
	}
	if res.Status != StatusSkipped {
		for _, text := range append(c.SystemOut, c.SystemErr...) {
			if text = strings.TrimSpace(text); text != "" {
				output = append(output, text)
			}
		}
	}
	res.Output = strings.Join(output, "\n\n")
	return res
}

// Some tools group thousands: "1,234.5".
func parseSeconds(s string) time.Duration {
	secs, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(s), ",", ""), 64)
	if err != nil || !(secs > 0) || secs > 365*24*3600 {
		return 0
	}
	return time.Duration(secs * float64(time.Second))
}

// Most tools leave the time zone out. CI machines run on UTC, so it is read as that.
func parseTimestamp(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if at, err := time.Parse(layout, strings.TrimSpace(s)); err == nil && at.Year() > 2000 {
			return at.UTC(), true
		}
	}
	return time.Time{}, false
}

var (
	// Terminal colours, written as they are or as a character reference.
	ansiCodes = regexp.MustCompile(`(?:\x1b|&#0*27;|&#[xX]0*1[bB];)\[[0-9;?]*[A-Za-z]`)
	// References to control characters, which XML 1.0 does not allow.
	controlRefs   = regexp.MustCompile(`&#(?:0*(?:[0-8]|1[124-9]|2[0-9]|3[01])|[xX]0*(?:[0-8bBcCeEfF]|1[0-9a-fA-F]));`)
	otherEncoding = regexp.MustCompile(`(?i)^\s*<\?xml[^>]*encoding=["'](?:iso-8859-1|latin1|windows-1252)["']`)
)

// clean takes out what test output often carries into a report but XML does not allow, and Go's
// parser would refuse the whole file for.
func clean(raw []byte) []byte {
	raw = ansiCodes.ReplaceAll(raw, nil)
	raw = controlRefs.ReplaceAll(raw, nil)
	kept := raw[:0:0]
	for _, b := range raw {
		if b >= 0x20 || b == '\t' || b == '\n' || b == '\r' {
			kept = append(kept, b)
		}
	}
	// Bytes of another encoding are for charsetReader, when the file says it has one.
	if utf8.Valid(kept) || otherEncoding.Match(kept) {
		return kept
	}
	return bytes.ToValidUTF8(kept, []byte("\uFFFD"))
}

func charsetReader(charset string, input io.Reader) (io.Reader, error) {
	switch strings.ToLower(charset) {
	case "utf-8", "utf8", "us-ascii", "ascii":
		return input, nil
	case "iso-8859-1", "latin1", "windows-1252":
		raw, err := io.ReadAll(input)
		if err != nil {
			return nil, err
		}
		runes := make([]rune, len(raw))
		for i, b := range raw {
			runes[i] = rune(b)
		}
		return strings.NewReader(string(runes)), nil
	}
	return nil, fmt.Errorf("unsupported encoding %q", charset)
}
