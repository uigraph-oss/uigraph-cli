package ci

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setEnv sets only the given CI variables: the tests run in CI too, which sets its own.
func setEnv(t *testing.T, env map[string]string) {
	t.Helper()
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "GITHUB_") || strings.HasPrefix(name, "CI_") || name == "GITLAB_CI" {
			t.Setenv(name, "")
		}
	}
	for name, value := range env {
		t.Setenv(name, value)
	}
}

func githubEnv(more map[string]string) map[string]string {
	env := map[string]string{
		"GITHUB_ACTIONS": "true", "GITHUB_SERVER_URL": "https://github.com", "GITHUB_REPOSITORY": "o/r",
		"GITHUB_RUN_ID": "42", "GITHUB_RUN_ATTEMPT": "2", "GITHUB_JOB": "e2e",
		"GITHUB_SHA": "merge", "GITHUB_REF_TYPE": "branch", "GITHUB_REF_NAME": "main",
	}
	for k, v := range more {
		env[k] = v
	}
	return env
}

func TestDetect(t *testing.T) {
	event := filepath.Join(t.TempDir(), "event.json")
	if err := os.WriteFile(event, []byte(`{"pull_request":{"head":{"sha":"pushed"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	const url = "https://github.com/o/r/actions/runs/42/attempts/2"
	for name, c := range map[string]struct {
		env  map[string]string
		want Run
	}{
		"nowhere":       {nil, Run{}},
		"github branch": {githubEnv(nil), Run{ID: "github:42:2:e2e", URL: url, Commit: "merge", Branch: "main"}},
		"github tag":    {githubEnv(map[string]string{"GITHUB_REF_TYPE": "tag", "GITHUB_REF_NAME": "v1"}), Run{ID: "github:42:2:e2e", URL: url, Commit: "merge", Tag: "v1"}},
		"github pull request": {
			githubEnv(map[string]string{"GITHUB_REF_NAME": "7/merge", "GITHUB_HEAD_REF": "feat/x", "GITHUB_EVENT_PATH": event}),
			Run{ID: "github:42:2:e2e", URL: url, Commit: "pushed", Branch: "feat/x"},
		},
		"gitlab": {
			map[string]string{"GITLAB_CI": "true", "CI_JOB_ID": "9", "CI_JOB_URL": "https://gl/j/9", "CI_COMMIT_SHA": "abc", "CI_COMMIT_REF_NAME": "main"},
			Run{ID: "gitlab:9", URL: "https://gl/j/9", Commit: "abc", Branch: "main"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			setEnv(t, c.env)
			if got := Detect(); got != c.want {
				t.Errorf("got  %+v\nwant %+v", got, c.want)
			}
		})
	}
}
