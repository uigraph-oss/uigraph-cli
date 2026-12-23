package junit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func parse(t *testing.T, files ...string) (*Report, error) {
	t.Helper()
	var paths []string
	for i, content := range files {
		path := filepath.Join(t.TempDir(), fmt.Sprintf("r%d.xml", i))
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	return ParseFiles(paths)
}

func mustParse(t *testing.T, files ...string) *Report {
	t.Helper()
	r, err := parse(t, files...)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestParse_nestedSuites(t *testing.T) {
	r := mustParse(t, `<?xml version="1.0" encoding="UTF-8"?>
<testsuites name="tool name">
  <testsuite name="web" time="3.5" timestamp="2026-03-01T10:00:05">
    <testcase name="opens" time="0.25"/>
    <testsuite name="cart" time="1">
      <testcase name="adds" classname="cart.Add" time="1"/>
      <testsuite name="deep"><testcase name="works"/></testsuite>
    </testsuite>
  </testsuite>
  <testsuite name="api" timestamp="2026-03-01T10:00:00Z"><testcase name="answers" classname="api" time="1.5"/></testsuite>
</testsuites>`)
	var got []string
	for _, res := range r.Results {
		got = append(got, res.Suite+"|"+res.Name)
	}
	want := "web|opens,web › cart › cart.Add|adds,web › cart › deep|works,api|answers"
	if strings.Join(got, ",") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(got, ","), want)
	}
	if r.Passed != 4 || r.Failed != 0 || r.Skipped != 0 {
		t.Errorf("counts %d/%d/%d", r.Passed, r.Failed, r.Skipped)
	}
	// A suite's own time where it has one, or its tests' added up.
	if r.Duration != 5*time.Second {
		t.Errorf("duration %s, want 5s", r.Duration)
	}
	if want := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC); !r.StartedAt.Equal(want) {
		t.Errorf("started %s, want the earliest suite's %s", r.StartedAt, want)
	}
}

func TestParse_failuresErrorsAndSkips(t *testing.T) {
	r := mustParse(t, `<testsuite name="s">
  <testcase name="fails"><failure message="want 200, got 500" type="Assertion">at checkout.go:12</failure><system-out>POST /pay</system-out></testcase>
  <testcase name="breaks"><error type="NullPointer">NullPointer
  at Pay.java:3</error></testcase>
  <testcase name="both"><failure message="f"/><error message="e"/></testcase>
  <testcase name="waits"><skipped message="needs a card"/></testcase>
  <testcase name="off" status="notrun"/>
  <testcase name="chatty"><system-out>noise</system-out></testcase>
</testsuite>`)
	want := []Result{
		{Suite: "s", Name: "fails", Status: StatusFailed, Message: "want 200, got 500", Output: "at checkout.go:12\n\nPOST /pay"},
		{Suite: "s", Name: "breaks", Status: StatusError, Message: "NullPointer", Output: "NullPointer\n  at Pay.java:3"},
		{Suite: "s", Name: "both", Status: StatusError, Message: "e"},
		{Suite: "s", Name: "waits", Status: StatusSkipped, Message: "needs a card"},
		{Suite: "s", Name: "off", Status: StatusSkipped},
		{Suite: "s", Name: "chatty", Status: StatusPassed},
	}
	for i, w := range want {
		if r.Results[i] != w {
			t.Errorf("got  %+v\nwant %+v", r.Results[i], w)
		}
	}
	if r.Passed != 1 || r.Failed != 3 || r.Skipped != 2 {
		t.Errorf("counts %d/%d/%d", r.Passed, r.Failed, r.Skipped)
	}
}

func TestParse_severalFiles(t *testing.T) {
	r := mustParse(t,
		`<testsuite name="a" time="1"><testcase name="1"/></testsuite>`,
		`<testsuites><testsuite name="b" time="2"><testcase name="2"><failure/></testcase></testsuite></testsuites>`)
	if len(r.Results) != 2 || r.Passed != 1 || r.Failed != 1 || r.Duration != 3*time.Second {
		t.Errorf("%+v", r)
	}
}

func TestParse_refusesWhatIsNotAReport(t *testing.T) {
	for name, c := range map[string]struct{ in, want string }{
		"empty":         {" \n", "empty"},
		"cut short":     {`<testsuite name="a"><testcase name="1"/><testca`, "cut short"},
		"not XML":       {`{"tests": 3}`, "no XML element"},
		"other XML":     {`<coverage/>`, "<coverage>"},
		"written twice": {`<testsuite/><testsuite/>`, "second root"},
		"odd encoding":  {`<?xml version="1.0" encoding="koi8-r"?><testsuite/>`, "unsupported encoding"},
	} {
		// A good file next to it must not hide the bad one.
		_, err := parse(t, `<testsuite><testcase name="ok"/></testsuite>`, c.in)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "r1.xml") {
			t.Errorf("%s: %v, want the file and %q", name, err, c.want)
		}
	}
}

// Go's parser refuses the whole file for any of these, and test output has them often.
func TestParse_survivesTerminalOutput(t *testing.T) {
	r := mustParse(t, "<testsuite><testcase name=\"a\"><failure message=\"&#x1b;[31mred&#27;[0m\">\x1b[1mbold\x1b[0m\x00\x08 &#0;caf\xc3\xa9 \xff</failure></testcase></testsuite>",
		"<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><testsuite><testcase name=\"caf\xe9\"/></testsuite>")
	if got := r.Results[0]; got.Message != "red" || got.Output != "bold café \uFFFD" {
		t.Errorf("%q %q", got.Message, got.Output)
	}
	if got := r.Results[1].Name; got != "café" {
		t.Errorf("Latin-1 name %q", got)
	}
}

func TestFit(t *testing.T) {
	r := &Report{Passed: 500, Failed: 20, Skipped: 5}
	for i := range 525 {
		res := Result{Name: fmt.Sprintf("test %d", i), Status: StatusPassed}
		switch {
		case i%26 == 25:
			res.Status, res.Output = StatusFailed, "first line\n"+strings.Repeat("é", 20_000)+"\nlast line"
		case i%105 == 1:
			res.Status = StatusSkipped
		}
		r.Results = append(r.Results, res)
	}
	left := r.Fit(5000, 30_000)
	raw, _ := json.Marshal(r.Results)
	if len(raw) > 30_000 {
		t.Errorf("%d bytes, want at most 30000", len(raw))
	}
	if left == 0 || left+len(r.Results) != 525 {
		t.Errorf("%d kept and %d left out of 525", len(r.Results), left)
	}
	if r.Passed != 500 || r.Failed != 20 || r.Skipped != 5 {
		t.Error("the counts changed")
	}
	for i, res := range r.Results[:20] {
		if res.Status != StatusFailed || !strings.HasPrefix(res.Output, "first line") || !strings.HasSuffix(res.Output, "last line") || !strings.Contains(res.Output, "left out") {
			t.Fatalf("result %d: every failure must be kept, first, with both ends of its output: %+v", i, res)
		}
	}

	small := mustParse(t, `<testsuite><testcase name="1"/><testcase name="2"/><testcase name="3"/></testsuite>`)
	if left := small.Fit(5000, 30_000); left != 0 || len(small.Results) != 3 {
		t.Errorf("a small report lost %d tests", left)
	}
	if left := small.Fit(2, 30_000); left != 1 {
		t.Errorf("left %d, want 1 over the most results", left)
	}
}
