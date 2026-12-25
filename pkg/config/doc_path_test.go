package config

import (
	"os"
	"path/filepath"
	"testing"
)

// Links between docs are followed by path, so every doc needs its path from the repository's root,
// wherever its config file is.
func TestLoad_DocRepoPath(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{".git", ".uigraph/services", "docs"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(cwd) })
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("docs/refunds.md", "# Refunds")
	docs := "docs:\n  - name: Refunds\n    path: ./docs/refunds.md\n    fileType: markdown\n  - name: No path\n"
	for _, config := range []string{".uigraph.yaml", ".uigraph/services/pay.yaml"} {
		write(config, docs)
		cfg, err := Load(config)
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.Docs[0].RepoPath; got != "docs/refunds.md" {
			t.Errorf("%s: RepoPath = %q", config, got)
		}
		if got := cfg.Docs[1].RepoPath; got != "" {
			t.Errorf("%s: RepoPath without a path = %q", config, got)
		}
	}
}
