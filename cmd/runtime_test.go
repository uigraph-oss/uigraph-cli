package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uigraph-oss/uigraph-cli/pkg/runtime"
)

func TestWriteRuntimeAppendsAndReplaces(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".uigraph.yaml")
	orig := "version: 1\n# keep this comment\nservice:\n  name: svc\n"
	if err := os.WriteFile(path, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	rt := &runtime.Runtime{Setup: []string{"go mod download"}, Verify: runtime.Verify{Build: "go build ./..."}}
	if err := writeRuntime(path, rt, false); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(b), orig) {
		t.Fatalf("existing content changed:\n%s", b)
	}
	f, err := runtime.Load(path)
	if err != nil || f.Service != "svc" || f.Runtime.Verify.Build != "go build ./..." {
		t.Fatalf("reload: %+v %v", f, err)
	}
	rt.Verify.Build = "make build"
	if err := writeRuntime(path, rt, false); err == nil {
		t.Fatal("replaced an existing runtime: without --force")
	}
	if err := writeRuntime(path, rt, true); err != nil {
		t.Fatal(err)
	}
	if f, err := runtime.Load(path); err != nil || f.Runtime.Verify.Build != "make build" || f.Service != "svc" {
		t.Fatalf("after force: %+v %v", f, err)
	}
}
