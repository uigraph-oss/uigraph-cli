package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/uigraph-oss/uigraph-cli/pkg/ci"
	"github.com/uigraph-oss/uigraph-cli/pkg/config"
	"github.com/uigraph-oss/uigraph-cli/pkg/gateway"
	"github.com/uigraph-oss/uigraph-cli/pkg/git"
	"github.com/uigraph-oss/uigraph-cli/pkg/junit"
)

const (
	// nginx refuses a body over 1 MB unless told otherwise. This leaves room for the other fields.
	maxTestReportResultBytes = 800 << 10
	maxTestReportResults     = 5000
	maxTestReportFileBytes   = 20 << 20
)

var (
	testReportJUnit       []string
	testReportFile        string
	testReportPack        string
	testReportEnvironment string
	testReportExternalID  string
)

var testReportCmd = &cobra.Command{
	Use:   "test-report",
	Short: "Work with the test results of a CI job",
}

var testReportPushCmd = &cobra.Command{
	Use:   "push",
	Short: "Record test results on the service's Tests tab",
	Long: `Reads JUnit XML and records it as one run of a test pack, which is made the first time it is named.
Run it after the tests, also when they failed. It succeeds when the results were recorded, whatever they say.
Failure messages and output are sent as they are, so keep secrets out of what your tests print.
Requires the UIGRAPH_TOKEN environment variable, except for a dry run, which reaches no gateway.`,
	Example: `  uigraph-cli test-report push --junit 'results/*.xml' --pack E2E --environment ci
  uigraph-cli test-report push --junit '**/TEST-*.xml' --report report.html --pack E2E --environment staging`,
	Args:          cobra.NoArgs,
	SilenceUsage:  true,
	SilenceErrors: true, // Execute prints it
	RunE:          runTestReportPush,
}

func init() {
	f := testReportPushCmd.Flags()
	f.StringArrayVar(&testReportJUnit, "junit", nil, "JUnit XML file or glob, ** included (repeatable, required)")
	f.StringVar(&testReportFile, "report", "", "A Markdown, PDF or HTML report to attach")
	f.StringVar(&testReportPack, "pack", "", "Test pack to record the run in (required)")
	f.StringVar(&testReportEnvironment, "environment", "", "Where the tests ran, like ci or staging (required)")
	f.StringVar(&testReportExternalID, "external-id", "", "Identifies the run; pushing the same one again replaces it (defaults to the CI job and the results)")
	f.StringVar(&configPath, "config", ".uigraph.yaml", "Path to the config file that names the service")
	f.StringVar(&apiURL, "api-url", "", "Gateway API URL (defaults to UIGRAPH_GATEWAY_URL env var)")
	f.StringVar(&enterpriseEnv, "enterprise", "", "Push to the UiGraph gateway ("+enterpriseGatewayURL+")")
	f.Lookup("enterprise").NoOptDefVal = "DEFAULT"
	f.BoolVar(&dryRun, "dry-run", false, "Print the run without sending it (no token or gateway URL needed)")
	testReportPushCmd.MarkFlagsMutuallyExclusive("api-url", "enterprise")
	for _, name := range []string{"junit", "pack", "environment"} {
		_ = testReportPushCmd.MarkFlagRequired(name)
	}
	testReportCmd.AddCommand(testReportPushCmd)
}

func runTestReportPush(cmd *cobra.Command, _ []string) error {
	token := os.Getenv("UIGRAPH_TOKEN")
	if token == "" && !dryRun {
		return errors.New("error: UIGRAPH_TOKEN environment variable is required (GitHub gives no secrets to pull requests from forks)")
	}
	target, err := testReportGateway()
	if err != nil {
		return fmt.Errorf("error: %w", err)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("config error: %w", err)
	}
	if cfg.Service.Name == "" {
		return fmt.Errorf("error: %s has no service.name to record the results on", configPath)
	}

	req, left, err := buildTestReport(cfg.Service.Name, ci.Detect())
	if err != nil {
		return fmt.Errorf("error: %w", err)
	}
	var attached []byte
	if testReportFile != "" {
		if attached, req.ReportType, err = readReportFile(testReportFile); err != nil {
			return fmt.Errorf("error: %w", err)
		}
		req.ReportName = filepath.Base(testReportFile)
	}
	printTestReport(req, left)
	if dryRun {
		fmt.Println("\n(Dry run - no data sent to gateway)")
		return nil
	}

	client := gateway.NewClient(target, token)
	if attached != nil {
		if req.ReportAssetID, err = uploadReportFile(cmd.Context(), client, attached, req.ReportType); err != nil {
			return fmt.Errorf("error: failed to upload %s: %w", testReportFile, err)
		}
	}
	resp, err := client.SyncTestReport(cmd.Context(), *req)
	if err != nil {
		return fmt.Errorf("error: failed to record the test results: %w", err)
	}
	if resp.Created {
		fmt.Println("✓ Test run recorded")
	} else {
		fmt.Println("✓ Test run updated")
	}
	return nil
}

func testReportGateway() (string, error) {
	switch enterpriseEnv {
	case "":
	case "DEFAULT":
		return enterpriseGatewayURL, nil
	case "DEV":
		return enterpriseDevGatewayURL, nil
	default:
		return "", fmt.Errorf("--enterprise accepts no value or =DEV, got %q", enterpriseEnv)
	}
	target := apiURL
	if target == "" {
		target = os.Getenv("UIGRAPH_GATEWAY_URL")
	}
	if target == "" && !dryRun {
		return "", errors.New("gateway URL is required (set --enterprise, --api-url or UIGRAPH_GATEWAY_URL environment variable)")
	}
	return strings.TrimRight(target, "/"), nil
}

// buildTestReport reads the JUnit files into a request, and says how many tests were left out of
// it to keep it small enough to send.
func buildTestReport(service string, run ci.Run) (*gateway.TestReportSyncRequest, int, error) {
	files, err := findFiles(testReportJUnit)
	if err != nil {
		return nil, 0, err
	}
	report, err := junit.ParseFiles(files)
	if err != nil {
		return nil, 0, err
	}
	if len(report.Results) == 0 {
		return nil, 0, fmt.Errorf("no tests in %s; did the test run finish?", strings.Join(files, ", "))
	}

	externalID := testReportExternalID
	if externalID == "" {
		if externalID, err = testReportID(run, files); err != nil {
			return nil, 0, err
		}
	}
	if run.Commit == "" {
		meta := git.CaptureMetadata()
		run.Commit = meta.CommitHash
		// A detached HEAD has no branch; git calls it HEAD.
		if run.Branch == "" && meta.Branch != "HEAD" {
			run.Branch = meta.Branch
		}
	}

	left := report.Fit(maxTestReportResults, maxTestReportResultBytes)
	req := &gateway.TestReportSyncRequest{
		ServiceName:  service,
		PackName:     testReportPack,
		ExternalID:   externalID,
		Environment:  testReportEnvironment,
		ReleaseLabel: run.Tag,
		CommitHash:   run.Commit,
		Branch:       run.Branch,
		CIURL:        run.URL,
		DurationMs:   report.Duration.Milliseconds(),
		PassedCount:  report.Passed,
		FailedCount:  report.Failed,
		SkippedCount: report.Skipped,
		Results:      report.Results,
	}
	if !report.StartedAt.IsZero() {
		req.StartedAt = &report.StartedAt
	}
	return req, left, nil
}

// testReportID names the run by the CI job and what the results hold. The job alone is not
// enough: GitHub gives every job of a matrix the same name, and one job may push twice. With the
// results in it those stay apart, and pushing the same files again still replaces the run.
func testReportID(run ci.Run, files []string) (string, error) {
	h := sha256.New()
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			return "", err
		}
		sum := sha256.Sum256(raw)
		h.Write(sum[:])
	}
	source := run.ID
	if source == "" {
		source = "local"
	}
	return source + ":" + hex.EncodeToString(h.Sum(nil))[:16], nil
}

// findFiles expands the patterns. One that matches nothing is an error: it is most often a typo,
// or tests that never ran, and neither should look like a pass.
func findFiles(patterns []string) ([]string, error) {
	seen := map[string]bool{}
	var files []string
	for _, pattern := range patterns {
		matches, err := glob(pattern)
		if err != nil {
			return nil, fmt.Errorf("--junit %q: %w", pattern, err)
		}
		found := false
		for _, file := range matches {
			info, err := os.Stat(file)
			if err != nil {
				return nil, err
			}
			if info.IsDir() {
				continue
			}
			found = true
			if file = filepath.Clean(file); !seen[file] {
				seen[file] = true
				files = append(files, file)
			}
		}
		if !found {
			return nil, fmt.Errorf("no JUnit files match %q; did the tests run, and write their results there?", pattern)
		}
	}
	sort.Strings(files)
	return files, nil
}

// glob is filepath.Glob with ** for any number of folders.
func glob(pattern string) ([]string, error) {
	pattern = filepath.ToSlash(pattern)
	if !strings.Contains(pattern, "**") {
		return filepath.Glob(pattern)
	}
	parts := strings.Split(path.Clean(pattern), "/")
	var fixed int
	for fixed < len(parts) && !strings.ContainsAny(parts[fixed], "*?[\\") {
		fixed++
	}
	root := strings.Join(parts[:fixed], "/")
	switch {
	case root == "" && strings.HasPrefix(pattern, "/"):
		root = "/"
	case root == "":
		root = "."
	}
	if _, err := path.Match(strings.Join(parts[fixed:], "/"), ""); err != nil {
		return nil, err
	}
	var out []string
	err := filepath.WalkDir(root, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			if name := d.Name(); file != root && (name == ".git" || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		if matchParts(parts[fixed:], strings.Split(filepath.ToSlash(rel), "/")) {
			out = append(out, file)
		}
		return nil
	})
	return out, err
}

func matchParts(pattern, name []string) bool {
	if len(pattern) == 0 {
		return len(name) == 0
	}
	if pattern[0] == "**" {
		for skip := 0; skip <= len(name); skip++ {
			if matchParts(pattern[1:], name[skip:]) {
				return true
			}
		}
		return false
	}
	if len(name) == 0 {
		return false
	}
	ok, err := path.Match(pattern[0], name[0])
	return err == nil && ok && matchParts(pattern[1:], name[1:])
}

func readReportFile(file string) ([]byte, string, error) {
	var kind string
	switch strings.ToLower(filepath.Ext(file)) {
	case ".md", ".markdown":
		kind = "markdown"
	case ".pdf":
		kind = "pdf"
	case ".html", ".htm":
		kind = "html"
	default:
		return nil, "", fmt.Errorf("--report %q must be one Markdown (.md), PDF (.pdf) or HTML (.html) file", file)
	}
	info, err := os.Stat(file)
	if err != nil {
		return nil, "", fmt.Errorf("--report: %w", err)
	}
	switch {
	case info.IsDir():
		return nil, "", fmt.Errorf("--report %q is a folder; it takes one file", file)
	case info.Size() == 0:
		return nil, "", fmt.Errorf("--report %q is empty", file)
	case info.Size() > maxTestReportFileBytes:
		return nil, "", fmt.Errorf("--report %q is %d MB; the most is %d MB", file, info.Size()>>20, maxTestReportFileBytes>>20)
	}
	raw, err := os.ReadFile(file)
	return raw, kind, err
}

func uploadReportFile(ctx context.Context, client *gateway.Client, content []byte, kind string) (string, error) {
	sum := sha256.Sum256(content)
	asset, err := client.PrepareAsset(ctx, hex.EncodeToString(sum[:]))
	if err != nil {
		return "", err
	}
	// An HTML report can hold scripts. Stored as plain bytes, a link to it downloads the file
	// instead of running it.
	name := "report.bin"
	if kind == "html" {
		kind = ""
	}
	return asset.AssetID, uploadToS3(ctx, asset.UploadURL, content, kind, name)
}

func printTestReport(req *gateway.TestReportSyncRequest, left int) {
	fmt.Printf("🧪 %s: %d passed, %d failed, %d skipped\n", req.PackName, req.PassedCount, req.FailedCount, req.SkippedCount)
	for _, line := range [][2]string{
		{"Service", req.ServiceName}, {"Environment", req.Environment}, {"Commit", req.CommitHash}, {"Branch", req.Branch},
		{"Release", req.ReleaseLabel}, {"CI", req.CIURL}, {"Report", req.ReportName}, {"Run", req.ExternalID},
	} {
		if line[1] != "" {
			fmt.Printf("  %-12s %s\n", line[0]+":", line[1])
		}
	}
	if left > 0 {
		fmt.Printf("⚠️  The report is large: %d of %d tests are only in the counts, passed ones first\n", left, req.PassedCount+req.FailedCount+req.SkippedCount)
	}
}
