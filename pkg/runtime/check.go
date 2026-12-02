package runtime

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Step statuses.
const (
	StepPassed  = "passed"
	StepFailed  = "failed"
	StepSkipped = "skipped" // blocked by an earlier failure
	// StepNeedsSecrets: a secret the step needs has no value here.
	StepNeedsSecrets = "needs_secrets"
)

// Readiness, as Autopilot stores it.
const (
	Ready    = "ready"
	NotReady = "not_ready"
)

// Reason codes for not_ready, matching the design's readiness states.
const (
	ReasonNeedsSecrets    = "needs_secrets"
	ReasonPrivateNetwork  = "needs_private_network"
	ReasonCantBuild       = "cant_build"
	ReasonTestsFailing    = "tests_failing"
	ReasonNothingToVerify = "nothing_to_verify"
)

// Step is one command of a check run.
type Step struct {
	Name    string  `json:"name"` // setup[0], build, lint, test:unit
	Command string  `json:"command"`
	Status  string  `json:"status"`
	Detail  string  `json:"detail,omitempty"`
	Seconds float64 `json:"seconds,omitempty"`
}

type Reason struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// Steps lists a runtime's steps in run order: setup, build, lint, tests.
func (rt *Runtime) Steps() []Step {
	var out []Step
	for i, c := range rt.Setup {
		out = append(out, Step{Name: fmt.Sprintf("setup[%d]", i), Command: c})
	}
	if rt.Verify.Build != "" {
		out = append(out, Step{Name: "build", Command: rt.Verify.Build})
	}
	if rt.Verify.Lint != "" {
		out = append(out, Step{Name: "lint", Command: rt.Verify.Lint})
	}
	for _, k := range sortedKeys(rt.Verify.Test) {
		if c := rt.Verify.Test[k]; c != "" {
			out = append(out, Step{Name: "test:" + k, Command: c})
		}
	}
	return out
}

// SecretsFor are the secrets step needs: those naming it (setup[N] matches
// "setup") plus those with no needed_for, which every step may need.
func (rt *Runtime) SecretsFor(step string) []string {
	kind, _, _ := strings.Cut(step, "[")
	var out []string
	for _, s := range rt.Secrets {
		if len(s.NeededFor) == 0 || slices.Contains(s.NeededFor, kind) || slices.Contains(s.NeededFor, step) {
			out = append(out, s.Name)
		}
	}
	return out
}

// Lint checks a parsed runtime against the repo in dir: the make targets,
// package scripts and compose file it names exist, and needed_for names real
// steps. It returns problems (the profile cannot work) and warnings.
func Lint(rt *Runtime, dir string) (problems, warnings []string) {
	r, err := readRepo(dir)
	if err != nil {
		return []string{err.Error()}, nil
	}
	for _, st := range append(rt.Steps(), Step{Name: "run", Command: rt.Run}) {
		if st.Command == "" {
			continue
		}
		for _, p := range r.commandProblems(st.Command) {
			problems = append(problems, st.Name+": "+p)
		}
	}
	if c := rt.Dependencies.Compose; c != "" {
		if _, err := os.Stat(filepath.Join(dir, c)); err != nil {
			problems = append(problems, fmt.Sprintf("dependencies.compose: %s not found", c))
		}
	}
	for _, s := range rt.Dependencies.Services {
		if _, ok := sidecars[s]; !ok {
			warnings = append(warnings, fmt.Sprintf("dependencies.services: %s has no local sidecar image; `check --run` will not start it", s))
		}
	}
	names := map[string]bool{"setup": true, "build": true, "lint": true, "run": true}
	for k := range rt.Verify.Test {
		names["test:"+k] = true
	}
	for _, s := range rt.Secrets {
		for _, n := range s.NeededFor {
			if !names[n] {
				warnings = append(warnings, fmt.Sprintf("secrets.%s.needed_for: no step %q", s.Name, n))
			}
		}
	}
	if rt.Verify.Build == "" && len(rt.Verify.Test) == 0 {
		problems = append(problems, "verify: no build and no tests, so a change could never be verified")
	}
	return problems, warnings
}

var (
	cmdSplit = regexp.MustCompile(`\s*(?:&&|\|\||;)\s*`)
	pnpmOwn  = map[string]bool{"install": true, "i": true, "add": true, "exec": true, "dlx": true, "run": true, "x": true, "rebuild": true, "audit": true, "why": true}
)

// commandProblems understands just enough shell to check `cd`, `make` and
// package-manager script calls; anything else is taken on trust.
func (r *repo) commandProblems(cmd string) []string {
	var out []string
	cur := r
	for _, seg := range cmdSplit.Split(cmd, -1) {
		f := strings.Fields(seg)
		for len(f) > 0 && strings.Contains(f[0], "=") && !strings.HasPrefix(f[0], "-") {
			f = f[1:] // VAR=value prefixes
		}
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "cd":
			if len(f) < 2 || strings.ContainsAny(f[1], "$~") {
				return out
			}
			next, err := readRepo(filepath.Join(cur.dir, f[1]))
			if err != nil {
				return append(out, fmt.Sprintf("cd %s: no such directory", f[1]))
			}
			cur = next
		case "make":
			for _, a := range f[1:] {
				if strings.HasPrefix(a, "-") {
					break // -C and friends: don't guess
				}
				if !strings.Contains(a, "=") && !cur.targets[a] {
					out = append(out, fmt.Sprintf("make target %q not in the Makefile", a))
				}
			}
		case "pnpm", "npm", "yarn":
			script := ""
			switch {
			case len(f) >= 3 && f[1] == "run":
				script = f[2]
			case len(f) >= 2 && (f[1] == "test" || f[1] == "start"):
				script = f[1]
			case len(f) >= 2 && f[0] != "npm" && !pnpmOwn[f[1]] && !strings.HasPrefix(f[1], "-"):
				script = f[1]
			}
			if script == "" {
				continue
			}
			if !cur.files["package.json"] {
				out = append(out, fmt.Sprintf("%s %s: no package.json", f[0], script))
			} else if _, ok := cur.scripts[script]; !ok {
				out = append(out, fmt.Sprintf("package.json has no %q script", script))
			}
		}
	}
	return out
}

// Outcome turns step results into a readiness and its reasons. A run that
// never happened (no steps run) is not evidence of anything.
func Outcome(rt *Runtime, steps []Step) (string, []Reason) {
	var reasons []Reason
	var missing, failedSetup, failedTests []string
	for _, s := range steps {
		switch s.Status {
		case StepNeedsSecrets:
			for _, n := range strings.Split(s.Detail, ", ") {
				if n != "" && !slices.Contains(missing, n) {
					missing = append(missing, n)
				}
			}
		case StepFailed:
			if strings.HasPrefix(s.Name, "test:") {
				failedTests = append(failedTests, s.Name)
			} else {
				failedSetup = append(failedSetup, s.Name)
			}
		}
	}
	if len(failedSetup) > 0 {
		reasons = append(reasons, Reason{ReasonCantBuild, "failed: " + strings.Join(failedSetup, ", ")})
	}
	if len(failedTests) > 0 {
		reasons = append(reasons, Reason{ReasonTestsFailing, "failed: " + strings.Join(failedTests, ", ")})
	}
	if len(missing) > 0 {
		reasons = append(reasons, Reason{ReasonNeedsSecrets, "no value for " + strings.Join(missing, ", ")})
	}
	if len(rt.Network.Internal) > 0 {
		reasons = append(reasons, Reason{ReasonPrivateNetwork, "tests need " + strings.Join(rt.Network.Internal, ", ")})
	}
	if rt.Verify.Build == "" && len(rt.Verify.Test) == 0 {
		reasons = append(reasons, Reason{ReasonNothingToVerify, "verify has no build and no tests"})
	}
	if len(reasons) > 0 {
		return NotReady, reasons
	}
	return Ready, nil
}

// Report is what `uigraph runtime check --report` sends to Autopilot.
type Report struct {
	Status  string   `json:"status"`
	Reasons []Reason `json:"reasons"`
	Commit  string   `json:"commit"`
	// Runtime is the checked section as YAML, so Autopilot keeps the
	// profile the result belongs to.
	Runtime string `json:"runtime"`
	Steps   []Step `json:"steps"`
}

func (r Report) JSON() ([]byte, error) { return json.MarshalIndent(r, "", "  ") }
