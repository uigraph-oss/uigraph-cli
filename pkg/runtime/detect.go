package runtime

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Detection is a proposed runtime section and what the engineer should
// review in it. Nothing in it is a secret value: secrets are names only.
type Detection struct {
	Runtime *Runtime
	// Notes explain choices and list what detect could not decide.
	Notes []string
}

// repo is what detect reads from a checkout.
type repo struct {
	dir       string
	files     map[string]bool
	makeVars  map[string]string // NAME ?= value / NAME = value
	targets   map[string]bool
	scripts   map[string]string // package.json scripts
	pm        string            // pnpm, npm, yarn
	ciRuns    []ciStep
	ciImages  []string // CI job service images
	ciEnv     map[string]string
	dockerTxt string
}

type ciStep struct {
	run string // the step's run script, or "" for a uses: step
	env map[string]string
}

// Detect inspects dir (a service's directory, usually a repo root) and
// proposes a runtime section. The CI workflow is the most reliable record of
// how tests really run, so its commands win over Makefile targets, which win
// over language defaults.
func Detect(dir string) (*Detection, error) {
	r, err := readRepo(dir)
	if err != nil {
		return nil, err
	}
	d := &Detection{Runtime: &Runtime{}}
	rt := d.Runtime
	hasGo, hasNode := r.files["go.mod"], r.files["package.json"]
	var build, unit, lint []string

	if hasGo {
		rt.Stack = append(rt.Stack, "go")
		rt.Setup = append(rt.Setup, "go mod download")
		build = append(build, r.pick("build", "go build", "go build ./..."))
		unit = append(unit, r.goUnit())
		lint = append(lint, r.pickMake("lint", "go vet ./..."))
	}
	if hasNode {
		rt.Stack = append(rt.Stack, "node")
		rt.Setup = append(rt.Setup, r.registrySetup(d)...)
		rt.Setup = append(rt.Setup, r.install())
		if _, ok := r.scripts["build"]; ok {
			build = append(build, r.pm+" run build")
		}
		if _, ok := r.scripts["test"]; ok {
			unit = append(unit, r.pm+" test")
		}
		var l []string
		for _, s := range []string{"lint", "typecheck"} {
			if _, ok := r.scripts[s]; ok {
				l = append(l, r.pm+" run "+s)
			}
		}
		if len(l) > 0 {
			lint = append(lint, strings.Join(l, " && "))
		}
		for _, s := range []string{"e2e", "test:e2e"} {
			if _, ok := r.scripts[s]; ok {
				d.note("package.json has an %q script (browser tests); not added to verify, since the sandbox base has no browsers", s)
			}
		}
	}
	if !hasGo && !hasNode {
		d.note("no go.mod or package.json: fill in setup and verify by hand")
	}
	if r.dockerTxt != "" {
		rt.Stack = append(rt.Stack, "docker")
		if h := healthURL(r.dockerTxt); h != "" {
			rt.Health = h
		}
	}
	if len(build) > 0 {
		rt.Verify.Build = strings.Join(build, " && ")
	}
	if len(lint) > 0 {
		rt.Verify.Lint = strings.Join(lint, " && ")
	}
	if len(unit) > 0 {
		rt.Verify.Test = map[string]string{"unit": strings.Join(unit, " && ")}
	} else if s, ok := r.testScript(); ok {
		rt.Verify.Test = map[string]string{"unit": s}
	}
	// Without CI, a Makefile's integration target is the best record there
	// is. With CI, only what CI runs is proposed: a suite nobody runs is
	// likely broken, and would keep the service from ever being Ready.
	integration := r.targets["test-integration"] && !r.ciRunsTests()
	if integration {
		if rt.Verify.Test == nil {
			rt.Verify.Test = map[string]string{}
		}
		rt.Verify.Test["integration"] = "make test-integration"
	} else if r.targets["test-integration"] {
		d.note("the Makefile has test-integration, which CI does not run; not added. Add it under verify.test once it passes")
	}
	if v := dockerEnv(r.dockerTxt, "NODE_OPTIONS"); v != "" && hasNode {
		// The image build needs it (typically a bigger heap for the bundler).
		rt.Env = map[string]string{"NODE_OPTIONS": v}
	}
	r.dependencies(d, integration)
	r.secrets(d)
	rt.Run = r.runCommand(hasGo, hasNode)
	if rt.Run == "" {
		d.note("could not tell how to run the service; set run (and health) if previews need it")
	}
	return d, nil
}

func (d *Detection) note(format string, args ...any) {
	d.Notes = append(d.Notes, fmt.Sprintf(format, args...))
}

func readRepo(dir string) (*repo, error) {
	st, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", dir)
	}
	r := &repo{dir: dir, files: map[string]bool{}, makeVars: map[string]string{}, targets: map[string]bool{},
		scripts: map[string]string{}, ciEnv: map[string]string{}}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		r.files[e.Name()] = true
	}
	for _, mf := range []string{"GNUmakefile", "makefile", "Makefile"} {
		if r.files[mf] {
			r.readMakefile(filepath.Join(dir, mf))
		}
	}
	if r.files["package.json"] {
		var pkg struct {
			Scripts        map[string]string `json:"scripts"`
			PackageManager string            `json:"packageManager"`
		}
		b, err := os.ReadFile(filepath.Join(dir, "package.json"))
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &pkg); err != nil {
			return nil, fmt.Errorf("package.json: %w", err)
		}
		if pkg.Scripts != nil {
			r.scripts = pkg.Scripts
		}
		r.pm = packageManager(r.files, pkg.PackageManager)
	}
	if r.files["Dockerfile"] {
		b, _ := os.ReadFile(filepath.Join(dir, "Dockerfile"))
		r.dockerTxt = string(b)
	}
	r.readWorkflows()
	return r, nil
}

func packageManager(files map[string]bool, declared string) string {
	switch {
	case strings.HasPrefix(declared, "pnpm@"), files["pnpm-lock.yaml"]:
		return "pnpm"
	case strings.HasPrefix(declared, "yarn@"), files["yarn.lock"]:
		return "yarn"
	}
	return "npm"
}

var (
	makeTarget = regexp.MustCompile(`^([A-Za-z0-9_.-]+(?:\s+[A-Za-z0-9_.-]+)*)\s*:([^=]|$)`)
	makeVar    = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\s*(?:\?|:|\+)?=\s*(.*)$`)
)

func (r *repo) readMakefile(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "\t") || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if m := makeVar.FindStringSubmatch(line); m != nil {
			r.makeVars[m[1]] = strings.TrimSpace(m[2])
			continue
		}
		if m := makeTarget.FindStringSubmatch(line); m != nil {
			for _, t := range strings.Fields(m[1]) {
				if !strings.HasPrefix(t, ".") {
					r.targets[t] = true
				}
			}
		}
	}
}

type workflow struct {
	Env  map[string]string `yaml:"env"`
	Jobs map[string]struct {
		Env      map[string]string `yaml:"env"`
		Services map[string]struct {
			Image string `yaml:"image"`
		} `yaml:"services"`
		Steps []struct {
			Uses string            `yaml:"uses"`
			Run  string            `yaml:"run"`
			Env  map[string]string `yaml:"env"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

func (r *repo) readWorkflows() {
	files, _ := filepath.Glob(filepath.Join(r.dir, ".github", "workflows", "*.y*ml"))
	sort.Strings(files)
	for _, path := range files {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var w workflow
		if yaml.Unmarshal(b, &w) != nil {
			continue
		}
		jobs := sortedKeys(w.Jobs)
		for _, name := range jobs {
			job := w.Jobs[name]
			for k, v := range job.Env {
				r.ciEnv[k] = v
			}
			for _, s := range sortedKeys(job.Services) {
				r.ciImages = append(r.ciImages, job.Services[s].Image)
			}
			for _, st := range job.Steps {
				r.ciRuns = append(r.ciRuns, ciStep{run: st.Run, env: st.Env})
			}
		}
	}
}

// ciLines are the CI's shell commands, one per line, continuations joined.
func (r *repo) ciLines() []string {
	var out []string
	for _, s := range r.ciRuns {
		joined := strings.ReplaceAll(s.run, "\\\n", " ")
		for _, l := range strings.Split(joined, "\n") {
			l = strings.TrimSpace(l)
			if l != "" && !strings.HasPrefix(l, "#") {
				out = append(out, strings.Join(strings.Fields(l), " "))
			}
		}
	}
	return out
}

// pick prefers a CI line starting with prefix, then make <target>, then def.
func (r *repo) pick(target, prefix, def string) string {
	for _, l := range r.ciLines() {
		if strings.HasPrefix(l, prefix+" ") && !strings.Contains(l, "${{") {
			return l
		}
	}
	return r.pickMake(target, def)
}

func (r *repo) pickMake(target, def string) string {
	if r.targets[target] {
		return "make " + target
	}
	return def
}

func (r *repo) goUnit() string {
	for _, l := range r.ciLines() {
		if strings.HasPrefix(l, "go test ") && !strings.Contains(l, "${{") {
			return l
		}
	}
	for _, t := range []string{"test-unit", "unit", "test"} {
		if r.targets[t] {
			return "make " + t
		}
	}
	return "go test ./..."
}

func (r *repo) testScript() (string, bool) {
	for _, p := range []string{"scripts/test.sh", "test.sh", "bin/test"} {
		if st, err := os.Stat(filepath.Join(r.dir, p)); err == nil && !st.IsDir() {
			return "./" + p, true
		}
	}
	return "", false
}

func (r *repo) install() string {
	switch r.pm {
	case "pnpm":
		return "pnpm install --frozen-lockfile"
	case "yarn":
		return "yarn install --frozen-lockfile"
	}
	if r.files["package-lock.json"] {
		return "npm ci"
	}
	return "npm install"
}

var (
	secretRef   = regexp.MustCompile(`secrets\.([A-Za-z_][A-Za-z0-9_]*)`)
	scopedReg   = regexp.MustCompile(`(@[a-z0-9][a-z0-9._-]*):registry=https://([a-z0-9.-]+)`)
	hostInText  = regexp.MustCompile(`(?:https?:)?//([a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+)`)
	httpURLText = regexp.MustCompile(`https?://[^\s'"]+`)
	buildStep   = regexp.MustCompile(`\b(go (test|build|mod|run)|pnpm|npm|npx|yarn|make|pytest|cargo|mvn|gradle)\b`)
)

// registrySetup finds a private npm registry the CI authenticates to and
// writes the same .npmrc in setup, referring to the secret by name: npm and
// pnpm expand ${NAME} in .npmrc, so the value never appears in the profile.
func (r *repo) registrySetup(d *Detection) []string {
	for _, s := range r.ciRuns {
		m := scopedReg.FindStringSubmatch(s.run)
		ref := secretRef.FindStringSubmatch(s.run + envText(s.env))
		if m == nil || ref == nil {
			continue
		}
		scope, host, name := m[1], m[2], strings.ToUpper(ref[1])
		d.Runtime.Secrets = append(d.Runtime.Secrets, Secret{
			Name: name, Purpose: "install " + scope + " packages from " + host,
			Egress: []string{host}, NeededFor: []string{"setup"},
		})
		d.note("CI installs %s packages from %s with secret %s; set its value with `uigraph secrets set`", scope, host, name)
		return []string{fmt.Sprintf(`printf '%%s\n' '%s:registry=https://%s' '//%s/:_authToken=${%s}' >> "$HOME/.npmrc"`,
			scope, host, host, name)}
	}
	return nil
}

func envText(env map[string]string) string {
	var b strings.Builder
	for _, k := range sortedKeys(env) {
		b.WriteString("\n" + env[k])
	}
	return b.String()
}

// secrets adds the other secrets CI's shell steps use, when the hosts they
// go to can be read from the same step; the rest are listed in notes. A
// secret only handed to an action (`with:`) is a deploy credential, not a
// test one, and is skipped.
func (r *repo) secrets(d *Detection) {
	have := map[string]bool{}
	for _, s := range d.Runtime.Secrets {
		have[s.Name] = true
	}
	var unplaced []string
	for _, s := range r.ciRuns {
		if s.run == "" {
			continue
		}
		text := s.run + envText(s.env)
		for _, m := range secretRef.FindAllStringSubmatch(text, -1) {
			name := strings.ToUpper(m[1])
			if have[name] || name == "GITHUB_TOKEN" || !secretNameRE.MatchString(name) {
				continue
			}
			have[name] = true
			var hosts []string
			for _, h := range hostInText.FindAllStringSubmatch(text, -1) {
				if !slices.Contains(hosts, h[1]) && hostRE.MatchString(h[1]) {
					hosts = append(hosts, h[1])
				}
			}
			// Only a step that builds or tests is evidence the tests need it;
			// a notification or deploy step's token is not a test secret.
			if len(hosts) == 0 || !buildStep.MatchString(s.run) {
				unplaced = append(unplaced, name)
				continue
			}
			d.Runtime.Secrets = append(d.Runtime.Secrets, Secret{Name: name, Purpose: "used by CI", Egress: hosts})
		}
	}
	for _, f := range []string{".env.example", ".env.sample", ".env.template", ".env.test.example"} {
		if r.files[f] {
			unplaced = append(unplaced, r.envExampleSecrets(d, filepath.Join(r.dir, f), have)...)
		}
	}
	if len(unplaced) > 0 {
		d.note("left out secrets not clearly used by tests, or with no known egress host: %s. If tests need one, add it under secrets with the hosts it is sent to", strings.Join(unplaced, ", "))
	}
}

// knownEgress maps well-known secret name prefixes to their API hosts.
var knownEgress = map[string]string{
	"STRIPE": "api.stripe.com", "OPENAI": "api.openai.com", "ANTHROPIC": "api.anthropic.com",
	"GITHUB": "api.github.com", "SLACK": "slack.com", "SENDGRID": "api.sendgrid.com",
	"TWILIO": "api.twilio.com", "LINEAR": "api.linear.app", "FIGMA": "api.figma.com",
}

var secretish = regexp.MustCompile(`(?i)(KEY|TOKEN|SECRET|PASSWORD|PASSWD|CREDENTIALS?)$`)

func (r *repo) envExampleSecrets(d *Detection, path string, have map[string]bool) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	var unplaced []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(sc.Text()), "export "))
		name, _, ok := strings.Cut(line, "=")
		name = strings.TrimSpace(name)
		if !ok || strings.HasPrefix(line, "#") || !secretish.MatchString(name) || !secretNameRE.MatchString(name) || have[name] {
			continue
		}
		have[name] = true
		prefix, _, _ := strings.Cut(name, "_")
		if host, ok := knownEgress[prefix]; ok {
			d.Runtime.Secrets = append(d.Runtime.Secrets, Secret{Name: name, Purpose: "from " + filepath.Base(path), Egress: []string{host}})
			continue
		}
		unplaced = append(unplaced, name)
	}
	return unplaced
}

var knownServices = []string{"postgres", "redis", "mysql", "mongo", "minio"}

// dependencies finds sidecar services from CI job services, compose files
// and database URLs in the Makefile and CI env, and keeps local URLs (test
// fixtures, not secrets) as env so tests find their sidecars.
func (r *repo) dependencies(d *Detection, withMake bool) {
	set := map[string]bool{}
	for _, img := range r.ciImages {
		if s := serviceOf(img); s != "" {
			set[s] = true
		}
	}
	for _, name := range []string{"docker-compose.test.yml", "docker-compose.test.yaml", "compose.test.yml", "compose.test.yaml"} {
		if r.files[name] {
			d.Runtime.Dependencies.Compose = name
		}
	}
	// CI's job env is set for every step, so it is kept as env. A Makefile's
	// URL is only a sidecar hint: make supplies its own default, and
	// exporting it would point every other test at the database too.
	urls := map[string]string{}
	if withMake {
		for k, v := range r.makeVars {
			urls[k] = v
		}
	}
	for k, v := range r.ciEnv {
		urls[k] = v
	}
	for _, k := range sortedKeys(urls) {
		v := strings.Trim(urls[k], `"'`)
		scheme, rest, ok := strings.Cut(v, "://")
		if !ok || !envKeyRE.MatchString(k) || strings.Contains(v, "$") {
			continue
		}
		svc := map[string]string{"postgres": "postgres", "postgresql": "postgres", "redis": "redis", "mysql": "mysql", "mongodb": "mongo"}[scheme]
		host := rest
		if i := strings.LastIndex(host, "@"); i >= 0 {
			host = host[i+1:]
		}
		if svc == "" || (!strings.HasPrefix(host, "localhost") && !strings.HasPrefix(host, "127.0.0.1")) {
			continue
		}
		set[svc] = true
		if _, fromCI := r.ciEnv[k]; !fromCI {
			continue
		}
		if d.Runtime.Env == nil {
			d.Runtime.Env = map[string]string{}
		}
		d.Runtime.Env[k] = v
	}
	if d.Runtime.Dependencies.Compose == "" {
		for _, name := range []string{"docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml"} {
			if r.files[name] {
				b, _ := os.ReadFile(filepath.Join(r.dir, name))
				var c struct {
					Services map[string]struct {
						Image string `yaml:"image"`
					} `yaml:"services"`
				}
				if yaml.Unmarshal(b, &c) == nil {
					for _, s := range sortedKeys(c.Services) {
						if svc := serviceOf(c.Services[s].Image); svc != "" {
							set[svc] = true
						}
					}
				}
			}
		}
	}
	for _, s := range knownServices {
		if set[s] {
			d.Runtime.Dependencies.Services = append(d.Runtime.Dependencies.Services, s)
		}
	}
}

func serviceOf(image string) string {
	base := image
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	base, _, _ = strings.Cut(base, ":")
	for _, s := range knownServices {
		if base == s || base == s+"ql" || (s == "mongo" && base == "mongodb") {
			return s
		}
	}
	return ""
}

func (r *repo) runCommand(hasGo, hasNode bool) string {
	if r.targets["run"] {
		return "make run"
	}
	if hasGo {
		if r.files["main.go"] {
			return "go run ."
		}
		mains, _ := filepath.Glob(filepath.Join(r.dir, "cmd", "*", "main.go"))
		if len(mains) == 1 {
			return "go run ./cmd/" + filepath.Base(filepath.Dir(mains[0]))
		}
	}
	if hasNode {
		for _, s := range []string{"start", "dev"} {
			if _, ok := r.scripts[s]; ok {
				return r.pm + " run " + s
			}
		}
	}
	return ""
}

// ciRunsTests reports whether CI runs any test command.
func (r *repo) ciRunsTests() bool {
	for _, l := range r.ciLines() {
		if testLine.MatchString(l) {
			return true
		}
	}
	return false
}

var testLine = regexp.MustCompile(`^(go test|(pnpm|npm|yarn)( run)? test|make test|pytest|cargo test)\b`)

// dockerEnv reads `ENV NAME=value` from a Dockerfile.
func dockerEnv(dockerfile, name string) string {
	for _, l := range strings.Split(dockerfile, "\n") {
		f := strings.Fields(l)
		if len(f) >= 2 && strings.EqualFold(f[0], "ENV") {
			for _, kv := range f[1:] {
				if k, v, ok := strings.Cut(kv, "="); ok && k == name {
					return strings.Trim(v, `"'`)
				}
			}
		}
	}
	return ""
}

// healthURL reads a Dockerfile HEALTHCHECK's URL.
func healthURL(dockerfile string) string {
	for _, l := range strings.Split(dockerfile, "\n") {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(l)), "HEALTHCHECK") {
			if u := httpURLText.FindString(l); u != "" {
				return u
			}
		}
	}
	return ""
}
