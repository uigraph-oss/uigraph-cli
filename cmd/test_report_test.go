package cmd

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uigraph-oss/uigraph-cli/pkg/ci"
	"github.com/uigraph-oss/uigraph-cli/pkg/gateway"
)

func write(t *testing.T, dir, name, content string) string {
	t.Helper()
	file := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestFindFiles(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a/TEST-1.xml", "x")
	write(t, dir, "a/b/c/TEST-2.xml", "x")
	write(t, dir, "a/b/other.xml", "x")
	write(t, dir, "node_modules/p/TEST-3.xml", "x")
	for pattern, want := range map[string]string{
		"a/*.xml":        "a/TEST-1.xml",
		"**/TEST-*.xml":  "a/TEST-1.xml a/b/c/TEST-2.xml",
		"a/**/TEST*.xml": "a/TEST-1.xml a/b/c/TEST-2.xml",
		"a/b/**":         "a/b/c/TEST-2.xml a/b/other.xml",
		"a/b/other.xml":  "a/b/other.xml",
	} {
		files, err := findFiles([]string{dir + "/" + pattern, dir + "/" + pattern})
		if err != nil {
			t.Errorf("%s: %v", pattern, err)
		}
		got := strings.ReplaceAll(filepath.ToSlash(strings.Join(files, " ")), filepath.ToSlash(dir)+"/", "")
		if got != want {
			t.Errorf("%s: got %q, want %q", pattern, got, want)
		}
	}
	for _, missing := range []string{"nope.xml", "nope/**/*.xml", "a"} {
		if _, err := findFiles([]string{dir + "/a/*.xml", dir + "/" + missing}); err == nil || !strings.Contains(err.Error(), missing) {
			t.Errorf("%s: %v, want an error that names it", missing, err)
		}
	}
}

func TestTestReportID(t *testing.T) {
	dir := t.TempDir()
	one := write(t, dir, "1.xml", `<testsuite time="1"/>`)
	two := write(t, dir, "2.xml", `<testsuite time="2"/>`)
	id := func(run, file string) string {
		s, err := testReportID(ci.Run{ID: run}, []string{file})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	first := id("github:1:1:e2e", one)
	if first != id("github:1:1:e2e", one) {
		t.Error("the same results pushed again must be the same run")
	}
	for name, other := range map[string]string{
		"another matrix job": id("github:1:1:e2e", two),
		"another attempt":    id("github:1:2:e2e", one),
		"another job":        id("github:1:1:smoke", one),
	} {
		if first == other {
			t.Errorf("%s would replace the run", name)
		}
	}
}

func TestReadReportFile(t *testing.T) {
	dir := t.TempDir()
	if _, kind, err := readReportFile(write(t, dir, "R.HTML", "<p>")); err != nil || kind != "html" {
		t.Errorf("%s %v", kind, err)
	}
	folder := filepath.Join(dir, "site.html")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{write(t, dir, "r.docx", "x"), write(t, dir, "empty.md", ""), folder, filepath.Join(dir, "none.pdf")} {
		if _, _, err := readReportFile(file); err == nil {
			t.Errorf("%s was accepted", file)
		}
	}
}

// The whole command against a gateway: an HTML report is stored as plain bytes, so that a link to
// it downloads the file, and the run refers to it.
func TestTestReportPush(t *testing.T) {
	dir := t.TempDir()
	junit := write(t, dir, "junit.xml", `<testsuite name="s"><testcase name="a"/><testcase name="b"><failure message="no"/></testcase></testsuite>`)
	report := write(t, dir, "report.html", "<script>alert(1)</script>")
	cfg := write(t, dir, ".uigraph.yaml", "version: 1\nservice:\n  name: payments\n")

	var pushed gateway.TestReportSyncRequest
	var stored, storedType string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/sync/asset/prepare":
			_ = json.NewEncoder(w).Encode(map[string]string{"assetId": "file_1", "uploadUrl": srv.URL + "/put"})
		case "/put":
			raw, _ := io.ReadAll(r.Body)
			stored, storedType = string(raw), r.Header.Get("Content-Type")
		case "/v1/sync/service/test-report":
			if r.Header.Get("X-API-Token") != "tok" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewDecoder(r.Body).Decode(&pushed)
			if pushed.ServiceName != "payments" {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"service \"other\" not found"}`))
				return
			}
			_, _ = w.Write([]byte(`{"created":true}`))
		}
	}))
	defer srv.Close()

	t.Setenv("UIGRAPH_TOKEN", "tok")
	run := func(config string) error {
		rootCmd.SetArgs([]string{"test-report", "push", "--junit", junit, "--report", report, "--pack", "E2E",
			"--environment", "ci", "--config", config, "--api-url", srv.URL + "/"})
		return rootCmd.Execute()
	}
	if err := run(cfg); err != nil {
		t.Fatal(err)
	}
	if stored != "<script>alert(1)</script>" || storedType != "application/octet-stream" {
		t.Errorf("stored %q as %s", stored, storedType)
	}
	if pushed.PackName != "E2E" || pushed.Environment != "ci" || pushed.PassedCount != 1 || pushed.FailedCount != 1 ||
		len(pushed.Results) != 2 || pushed.ReportAssetID != "file_1" || pushed.ReportType != "html" || pushed.ReportName != "report.html" {
		t.Errorf("pushed %+v", pushed)
	}

	err := run(write(t, dir, "other.yaml", "version: 1\nservice:\n  name: other\n"))
	if err == nil || !strings.Contains(err.Error(), `service "other" not found`) {
		t.Errorf("got %v, want the gateway's own words", err)
	}
	t.Setenv("UIGRAPH_TOKEN", "")
	if err := run(cfg); err == nil || !strings.Contains(err.Error(), "UIGRAPH_TOKEN") {
		t.Errorf("got %v, want it to ask for the token", err)
	}
}
