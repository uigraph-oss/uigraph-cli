package runtime

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// detectAndParse runs detect on a fixture repo and parses the proposal back
// the way `check` does, as a .uigraph.yaml.
func detectAndParse(t *testing.T, dir string) (*Detection, *Runtime) {
	t.Helper()
	d, err := Detect(dir)
	if err != nil {
		t.Fatal(err)
	}
	section, err := d.Runtime.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	f, err := Parse(append([]byte("service:\n  name: fixture\n"), section...))
	if err != nil {
		t.Fatalf("detect output does not parse: %v\n%s", err, section)
	}
	if problems, _ := Lint(f.Runtime, dir); len(problems) > 0 {
		t.Fatalf("detect output fails check: %v\n%s", problems, section)
	}
	return d, f.Runtime
}

func TestDetectGoService(t *testing.T) {
	d, rt := detectAndParse(t, "testdata/repos/goapi")
	if !slices.Equal(rt.Stack, []string{"go"}) || !slices.Equal(rt.Setup, []string{"go mod download"}) {
		t.Errorf("stack/setup: %v %v", rt.Stack, rt.Setup)
	}
	// CI's command wins over the Makefile's, which wins over a default.
	if c, _ := rt.TestCommand("unit"); c != "go test ./... -race -cover" {
		t.Errorf("unit = %q", c)
	}
	// CI runs tests, so the Makefile-only integration suite is only noted,
	// and the Makefile's database URL is not exported to every test.
	if _, ok := rt.TestCommand("integration"); ok || len(rt.Dependencies.Services) > 0 || len(rt.Env) > 0 {
		t.Errorf("integration %v deps %v env %v", rt.Verify.Test, rt.Dependencies.Services, rt.Env)
	}
	if !strings.Contains(strings.Join(d.Notes, "\n"), "test-integration") {
		t.Errorf("integration not noted: %v", d.Notes)
	}
	if rt.Verify.Build != "make build" || rt.Verify.Lint != "make lint" || rt.Run != "go run ./cmd/api" {
		t.Errorf("build %q lint %q run %q", rt.Verify.Build, rt.Verify.Lint, rt.Run)
	}
	// STRIPE_* has a known host; the rest are left for the engineer, and the
	// notify step's token is not a test secret.
	if len(rt.Secrets) != 1 || rt.Secrets[0].Name != "STRIPE_SECRET_KEY" || rt.Secrets[0].Egress[0] != "api.stripe.com" {
		t.Errorf("secrets: %+v", rt.Secrets)
	}
	notes := strings.Join(d.Notes, "\n")
	for _, want := range []string{"NOTIFY_TOKEN", "THING_KEY", "SOMETHING_TOKEN"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes miss %s:\n%s", want, notes)
		}
	}
}

// Without CI, the Makefile is the record: its integration target is used,
// with a postgres sidecar, but its URL stays in the Makefile.
func TestDetectMakefileIntegrationWithoutCI(t *testing.T) {
	dir := t.TempDir()
	mk := "TEST_DB ?= postgres://app:pw@localhost:5432/app\nbuild:\n\tgo build ./...\ntest-integration:\n\tgo test ./it/...\n"
	for name, body := range map[string]string{"go.mod": "module x\n", "Makefile": mk} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, rt := detectAndParse(t, dir)
	if c, _ := rt.TestCommand("integration"); c != "make test-integration" || !slices.Equal(rt.Dependencies.Services, []string{"postgres"}) || len(rt.Env) > 0 {
		t.Fatalf("test %v deps %v env %v", rt.Verify.Test, rt.Dependencies.Services, rt.Env)
	}
	// The local run's postgres sidecar takes the Makefile's credentials.
	got := sidecars["postgres"].env(localURLs(rt, dir))
	if !slices.Equal(got, []string{"POSTGRES_USER=app", "POSTGRES_PASSWORD=pw", "POSTGRES_DB=app"}) {
		t.Fatalf("sidecar env %v", got)
	}
}

func TestDetectNodeServiceWithPrivateRegistry(t *testing.T) {
	d, rt := detectAndParse(t, "testdata/repos/nodeweb")
	if len(rt.Setup) != 2 || rt.Setup[1] != "pnpm install --frozen-lockfile" {
		t.Fatalf("setup: %q", rt.Setup)
	}
	// The registry token is referenced by name in .npmrc, never by value.
	want := `printf '%s\n' '@acme-private:registry=https://npm.pkg.github.com' '//npm.pkg.github.com/:_authToken=${PACKAGES_READ_TOKEN}' >> "$HOME/.npmrc"`
	if rt.Setup[0] != want {
		t.Errorf("npmrc setup:\n got %s\nwant %s", rt.Setup[0], want)
	}
	if len(rt.Secrets) != 1 || rt.Secrets[0].Name != "PACKAGES_READ_TOKEN" ||
		!slices.Equal(rt.Secrets[0].Egress, []string{"npm.pkg.github.com"}) || !slices.Equal(rt.Secrets[0].NeededFor, []string{"setup"}) {
		t.Errorf("secrets: %+v (docker login secrets must not appear)", rt.Secrets)
	}
	if rt.Verify.Build != "pnpm run build" || rt.Verify.Lint != "pnpm run lint && pnpm run typecheck" || rt.Verify.Test["unit"] != "pnpm test" {
		t.Errorf("verify: %+v", rt.Verify)
	}
	if rt.Env["NODE_OPTIONS"] != "--max-old-space-size=4096" {
		t.Errorf("env %v", rt.Env)
	}
	if rt.Health != "http://localhost:80/healthz" || rt.Run != "pnpm run start" || !slices.Contains(rt.Stack, "docker") {
		t.Errorf("health %q run %q stack %v", rt.Health, rt.Run, rt.Stack)
	}
	if !strings.Contains(strings.Join(d.Notes, "\n"), `"e2e"`) {
		t.Errorf("e2e not noted: %v", d.Notes)
	}
}

func TestLintFindsBrokenCommands(t *testing.T) {
	rt := &Runtime{
		Setup:        []string{"pnpm install"},
		Dependencies: Dependencies{Compose: "nope.yml", Services: []string{"postgres", "kafka"}},
		Secrets:      []Secret{{Name: "K", Egress: []string{"a.com"}, NeededFor: []string{"test:e2e"}}},
		Verify: Verify{
			Build: "make build && make missing-target",
			Test:  map[string]string{"unit": "cd web && pnpm run nope", "other": "cd nowhere && make x"},
		},
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte("build:\n\tgo build ./...\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "web", "package.json"), []byte(`{"scripts":{"test":"vitest"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	problems, warnings := Lint(rt, dir)
	got := strings.Join(problems, "\n")
	for _, want := range []string{`make target "missing-target"`, `no "nope" script`, "cd nowhere", "nope.yml not found"} {
		if !strings.Contains(got, want) {
			t.Errorf("problems miss %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, `"build"`) {
		t.Errorf("existing target flagged:\n%s", got)
	}
	w := strings.Join(warnings, "\n")
	if !strings.Contains(w, "kafka") || !strings.Contains(w, `no step "test:e2e"`) {
		t.Errorf("warnings: %s", w)
	}
}

func TestOutcome(t *testing.T) {
	rt := &Runtime{Verify: Verify{Build: "b", Test: map[string]string{"unit": "u"}}}
	if s, r := Outcome(rt, []Step{{Name: "build", Status: StepPassed}, {Name: "test:unit", Status: StepPassed}}); s != Ready || r != nil {
		t.Errorf("all passed: %s %v", s, r)
	}
	s, r := Outcome(rt, []Step{{Name: "setup[0]", Status: StepNeedsSecrets, Detail: "A, B"}, {Name: "build", Status: StepSkipped}})
	if s != NotReady || len(r) != 1 || r[0].Code != ReasonNeedsSecrets || r[0].Detail != "no value for A, B" {
		t.Errorf("secrets: %s %v", s, r)
	}
	s, r = Outcome(rt, []Step{{Name: "build", Status: StepFailed}, {Name: "test:unit", Status: StepFailed}})
	if s != NotReady || len(r) != 2 || r[0].Code != ReasonCantBuild || r[1].Code != ReasonTestsFailing {
		t.Errorf("failures: %s %v", s, r)
	}
	rt.Network.Internal = []string{"payments.internal"}
	if _, r := Outcome(rt, nil); len(r) != 1 || r[0].Code != ReasonPrivateNetwork {
		t.Errorf("private network: %v", r)
	}
}

func TestSecretsFor(t *testing.T) {
	rt := &Runtime{Secrets: []Secret{
		{Name: "ALL", Egress: []string{"a.com"}},
		{Name: "SETUP", Egress: []string{"a.com"}, NeededFor: []string{"setup"}},
		{Name: "INT", Egress: []string{"a.com"}, NeededFor: []string{"test:integration"}},
	}}
	for step, want := range map[string][]string{
		"setup[1]": {"ALL", "SETUP"}, "build": {"ALL"}, "test:integration": {"ALL", "INT"}, "test:unit": {"ALL"},
	} {
		if got := rt.SecretsFor(step); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", step, got, want)
		}
	}
}
