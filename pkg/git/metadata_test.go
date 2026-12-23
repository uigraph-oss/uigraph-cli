package git

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// chdirTemp is t.Chdir, which needs a newer Go than go.mod asks for.
func chdirTemp(t *testing.T) {
	t.Helper()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(old); err != nil {
			t.Fatal(err)
		}
	})
}

func initRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available, skipping test")
	}
	chdirTemp(t)
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "x"},
	} {
		if _, err := runGitCommand(args...); err != nil {
			t.Fatal(err)
		}
	}
	hash, err := runGitCommand("rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(hash)
}

func TestCaptureMetadataPrefersGitOverGitHubSHA(t *testing.T) {
	head := initRepo(t)
	t.Setenv("GITHUB_SHA", "from-the-environment")

	meta := CaptureMetadata()
	if meta.Err != nil || meta.CommitHash != head {
		t.Fatalf("got hash %q, err %v; want %q", meta.CommitHash, meta.Err, head)
	}
}

func TestCaptureMetadataWithoutRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available, skipping test")
	}
	chdirTemp(t)

	t.Setenv("GITHUB_SHA", "")
	meta := CaptureMetadata()
	if meta.CommitHash != "" {
		t.Fatalf("want no hash, got %q", meta.CommitHash)
	}
	if meta.Err == nil || !strings.Contains(meta.Err.Error(), "not a git repository") {
		t.Fatalf("want git's own message, got %v", meta.Err)
	}

	t.Setenv("GITHUB_SHA", "abc123")
	if meta := CaptureMetadata(); meta.CommitHash != "abc123" || meta.Err == nil {
		t.Fatalf("got hash %q, err %v; want the GITHUB_SHA fallback and git's error", meta.CommitHash, meta.Err)
	}
}

func TestCaptureMetadata(t *testing.T) {
	// Check if git is available
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available, skipping test")
	}

	meta := CaptureMetadata()

	// We can't assert exact values since they depend on the repo state,
	// but we can check that the function runs without panic
	t.Logf("Commit Hash: %s", meta.CommitHash)
	t.Logf("Branch: %s", meta.Branch)
	t.Logf("Is Dirty: %v", meta.IsDirty)
	t.Logf("Remote URL: %s", meta.RemoteURL)
}

func TestCaptureMetadataStructure(t *testing.T) {
	// Test that CaptureMetadata returns a proper struct even if git fails
	meta := CaptureMetadata()

	// Check that the struct is not nil (it's a value, not pointer)
	if meta.CommitHash == "" && meta.Branch == "" && !meta.IsDirty && meta.RemoteURL == "" {
		t.Log("Git metadata appears empty (git might not be available or not in a repo)")
	}
}

func TestRunGitCommand(t *testing.T) {
	// Check if git is available
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available, skipping test")
	}

	tests := []struct {
		name    string
		args    []string
		wantErr bool
	}{
		{
			name:    "valid command - version",
			args:    []string{"--version"},
			wantErr: false,
		},
		{
			name:    "invalid command",
			args:    []string{"invalid-command-xyz"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := runGitCommand(tt.args...)
			if (err != nil) != tt.wantErr {
				t.Errorf("runGitCommand() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
