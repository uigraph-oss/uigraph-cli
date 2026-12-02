package runtime

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// RunOptions configure a local check run in Docker.
type RunOptions struct {
	// RepoRoot is mounted read-only and copied into the container, without
	// .git and node_modules, so setup never writes to the checkout.
	RepoRoot string
	// ServiceDir is the service's directory relative to RepoRoot; commands
	// run there, as in the sandbox image.
	ServiceDir string
	// Image overrides runtime.image (default DefaultBaseImage).
	Image string
	// LookupEnv finds secret values; the default is os.LookupEnv. Values are
	// passed to docker by name (-e NAME), never on its command line.
	LookupEnv func(string) (string, bool)
	// StepTimeout bounds each step (default 20 minutes).
	StepTimeout time.Duration
	// Log receives every step's output; Progress one line per step.
	Log      io.Writer
	Progress io.Writer
	// Docker is the docker binary (default "docker").
	Docker string
}

// srcDir matches the sandbox image's layout (uigraph-sandbox runtime.SrcDir).
const srcDir = "/workspace/src"

// sidecar is a dependency the local run can start.
type sidecar struct {
	image string
	env   func(urls []string) []string
	ready []string // command run in the sidecar until it succeeds
}

var sidecars = map[string]sidecar{
	"postgres": {
		image: "postgres:16-alpine",
		env: func(urls []string) []string {
			user, pass, db := "postgres", "postgres", "postgres"
			// Match the first local postgres URL the tests use, so they
			// connect with the credentials they already have.
			for _, raw := range urls {
				u, err := url.Parse(raw)
				if err != nil || !strings.HasPrefix(u.Scheme, "postgres") || u.User == nil {
					continue
				}
				user = u.User.Username()
				if p, ok := u.User.Password(); ok {
					pass = p
				}
				if d := strings.TrimPrefix(u.Path, "/"); d != "" {
					db = d
				}
				break
			}
			return []string{"POSTGRES_USER=" + user, "POSTGRES_PASSWORD=" + pass, "POSTGRES_DB=" + db}
		},
		ready: []string{"pg_isready", "-h", "127.0.0.1"},
	},
	"redis": {image: "redis:7-alpine", ready: []string{"redis-cli", "ping"}},
}

// Run runs the runtime's setup, build, lint and tests in the sandbox base
// image, with sidecars for its dependencies, and returns each step's result.
// A step whose secrets have no value here is not run (needs_secrets); after a
// setup, build or lint step that did not pass, the rest are skipped.
func Run(ctx context.Context, rt *Runtime, opt RunOptions) ([]Step, error) {
	if opt.Docker == "" {
		opt.Docker = "docker"
	}
	if opt.LookupEnv == nil {
		opt.LookupEnv = os.LookupEnv
	}
	if opt.StepTimeout == 0 {
		opt.StepTimeout = 20 * time.Minute
	}
	if opt.Log == nil {
		opt.Log = io.Discard
	}
	if opt.Progress == nil {
		opt.Progress = io.Discard
	}
	image := opt.Image
	if image == "" {
		image = rt.Image
	}
	if image == "" {
		image = DefaultBaseImage
	}
	root, err := filepath.Abs(opt.RepoRoot)
	if err != nil {
		return nil, err
	}
	d := docker{bin: opt.Docker}
	if _, err := d.out(ctx, "image", "inspect", "--format", "{{.Id}}", image); err != nil {
		return nil, fmt.Errorf("image %s not found locally: build the sandbox base image (uigraph-sandbox: make base-image) or pass --image", image)
	}

	name := "uigraph-check-" + randHex()
	args := []string{"run", "-d", "--name", name, "--label", "uigraph.runtime-check=1", "-v", root + ":/src:ro"}
	for _, k := range sortedKeys(rt.Env) {
		args = append(args, "-e", k+"="+rt.Env[k])
	}
	missing := map[string]bool{}
	var secretEnv []string
	for _, s := range rt.Secrets {
		if v, ok := opt.LookupEnv(s.Name); ok && v != "" {
			args = append(args, "-e", s.Name)
			secretEnv = append(secretEnv, s.Name+"="+v)
		} else {
			missing[s.Name] = true
		}
	}
	args = append(args, image, "sleep", "infinity")
	containers := []string{name}
	defer func() {
		// The run's own context may be cancelled; clean up regardless.
		cctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, _ = d.out(cctx, append([]string{"rm", "-f"}, containers...)...)
	}()
	if _, err := d.outEnv(ctx, secretEnv, args...); err != nil {
		return nil, fmt.Errorf("start container: %w", err)
	}
	if out, err := d.out(ctx, "exec", name, "sh", "-ec",
		"mkdir -p "+srcDir+" && tar -C /src --exclude=node_modules --exclude=.git -cf - . | tar -C "+srcDir+" -xf -"); err != nil {
		return nil, fmt.Errorf("copy the repo into the container: %w: %s", err, out)
	}
	for _, svc := range rt.Dependencies.Services {
		sc, ok := sidecars[svc]
		if !ok {
			continue
		}
		sname := name + "-" + svc
		sargs := []string{"run", "-d", "--name", sname, "--label", "uigraph.runtime-check=1", "--network", "container:" + name}
		if sc.env != nil {
			for _, e := range sc.env(localURLs(rt, filepath.Join(root, opt.ServiceDir))) {
				sargs = append(sargs, "-e", e)
			}
		}
		containers = append(containers, sname)
		if out, err := d.out(ctx, append(sargs, sc.image)...); err != nil {
			return nil, fmt.Errorf("start %s: %w: %s", svc, err, out)
		}
		if err := d.waitReady(ctx, sname, sc.ready); err != nil {
			return nil, fmt.Errorf("%s did not become ready: %w", svc, err)
		}
		_, _ = fmt.Fprintf(opt.Progress, "  ✓ %s sidecar ready\n", svc)
	}
	if rt.Dependencies.Compose != "" {
		_, _ = fmt.Fprintf(opt.Progress, "  ! dependencies.compose (%s) is started by the sandbox, not by a local check\n", rt.Dependencies.Compose)
	}

	workdir := srcDir
	if sd := path.Clean(filepath.ToSlash(opt.ServiceDir)); sd != "." && sd != "" {
		workdir = path.Join(srcDir, sd)
	}
	steps := rt.Steps()
	blocked := ""
	offline := false
	for i := range steps {
		st := &steps[i]
		if blocked != "" {
			st.Status, st.Detail = StepSkipped, "after "+blocked
			progress(opt.Progress, st)
			continue
		}
		// Once dependencies are installed, cut the network like the sandbox
		// does, unless the profile declares hosts tests must reach (a local
		// run cannot allowlist them).
		if !offline && !strings.HasPrefix(st.Name, "setup") && len(rt.EgressHosts()) == 0 {
			if _, err := d.out(ctx, "network", "disconnect", "bridge", name); err == nil {
				offline = true
			}
		}
		var need []string
		for _, s := range rt.SecretsFor(st.Name) {
			if missing[s] {
				need = append(need, s)
			}
		}
		if len(need) > 0 {
			st.Status, st.Detail = StepNeedsSecrets, strings.Join(need, ", ")
		} else {
			d.step(ctx, name, workdir, st, opt)
		}
		progress(opt.Progress, st)
		if st.Status != StepPassed && !strings.HasPrefix(st.Name, "test:") {
			blocked = st.Name
		}
	}
	return steps, ctx.Err()
}

// localURLs are the connection URLs the tests may use: the profile's env,
// then the defaults in the service's Makefile.
func localURLs(rt *Runtime, dir string) []string {
	var out []string
	for _, k := range sortedKeys(rt.Env) {
		out = append(out, rt.Env[k])
	}
	if r, err := readRepo(dir); err == nil {
		for _, k := range sortedKeys(r.makeVars) {
			out = append(out, strings.Trim(r.makeVars[k], `"'`))
		}
	}
	return out
}

func progress(w io.Writer, st *Step) {
	mark := map[string]string{StepPassed: "✓", StepFailed: "✗", StepNeedsSecrets: "…", StepSkipped: "-"}[st.Status]
	_, _ = fmt.Fprintf(w, "  %s %-12s %s", mark, st.Name, st.Status)
	if st.Seconds > 0 {
		_, _ = fmt.Fprintf(w, " (%.0fs)", st.Seconds)
	}
	if st.Detail != "" {
		_, _ = fmt.Fprintf(w, ": %s", st.Detail)
	}
	_, _ = fmt.Fprintln(w)
}

// step runs one command and records its result. The last lines of a
// failing step's output go into Detail.
func (d docker) step(ctx context.Context, container, workdir string, st *Step, opt RunOptions) {
	sctx, cancel := context.WithTimeout(ctx, opt.StepTimeout)
	defer cancel()
	_, _ = fmt.Fprintf(opt.Log, "\n=== %s: %s\n", st.Name, st.Command)
	var tail tailBuffer
	cmd := exec.CommandContext(sctx, d.bin, "exec", "-w", workdir, container, "/bin/sh", "-ec", st.Command)
	cmd.Stdout = io.MultiWriter(opt.Log, &tail)
	cmd.Stderr = cmd.Stdout
	start := time.Now()
	err := cmd.Run()
	st.Seconds = time.Since(start).Seconds()
	switch {
	case err == nil:
		st.Status = StepPassed
	case errors.Is(sctx.Err(), context.DeadlineExceeded):
		st.Status, st.Detail = StepFailed, fmt.Sprintf("timed out after %s", opt.StepTimeout)
	default:
		st.Status, st.Detail = StepFailed, fmt.Sprintf("%v; last output:\n%s", err, tail.String())
	}
}

type docker struct{ bin string }

func (d docker) out(ctx context.Context, args ...string) (string, error) {
	return d.outEnv(ctx, nil, args...)
}

// outEnv runs docker with extra environment (secret values, which docker
// reads for -e NAME), so they never appear in its argv.
func (d docker) outEnv(ctx context.Context, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, d.bin, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var b bytes.Buffer
	cmd.Stdout, cmd.Stderr = &b, &b
	err := cmd.Run()
	return strings.TrimSpace(b.String()), err
}

func (d docker) waitReady(ctx context.Context, container string, probe []string) error {
	deadline := time.Now().Add(90 * time.Second)
	for {
		if len(probe) == 0 {
			return nil
		}
		if _, err := d.out(ctx, append([]string{"exec", container}, probe...)...); err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("timed out")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// tailBuffer keeps the last 30 lines written to it.
type tailBuffer struct{ lines []string }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.lines = append(t.lines, strings.Split(strings.TrimRight(string(p), "\n"), "\n")...)
	if n := len(t.lines); n > 30 {
		t.lines = t.lines[n-30:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return strings.Join(t.lines, "\n") }

func randHex() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
