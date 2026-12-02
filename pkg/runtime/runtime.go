// Package runtime is the `runtime:` section of a service's .uigraph.yaml: how
// to set up, run, build and test the service, what it depends on, and the
// names (never values) of the secrets its tests need.
//
// The CLI owns the canonical schema. uigraph-sandbox parses the same section
// to build a service's sandbox image, and the two must not drift: the schema
// is also written down as schema/runtime.schema.json, and both repos carry a
// copy of it and of testdata/schema, with a test (schema_parity_test.go, the
// same file in both) that checks the Go types and patterns against the JSON
// Schema and every fixture against the parser. Changing a field means
// changing it here, in the JSON Schema and in the fixtures, then copying
// schema/ and testdata/schema/ to uigraph-sandbox's internal/runtime.
package runtime

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// DefaultBaseImage is the sandbox base image used when a runtime names none.
const DefaultBaseImage = "uigraph-sandbox-base:dev"

// Runtime is how to set up, run, build and test a service. The JSON names
// match the YAML ones, so a JSON copy validates against the same schema.
type Runtime struct {
	// Image is the base to layer on. Empty: DefaultBaseImage.
	Image string `yaml:"image,omitempty" json:"image,omitempty"`
	// Stack is informational (go, node, docker...); detect fills it.
	Stack []string `yaml:"stack,omitempty" json:"stack,omitempty"`
	// Setup runs once, with network, in the service directory: installing
	// dependencies. In the sandbox it runs at image build time.
	Setup        []string          `yaml:"setup,omitempty" json:"setup,omitempty"`
	Dependencies Dependencies      `yaml:"dependencies,omitempty" json:"dependencies,omitzero"`
	Env          map[string]string `yaml:"env,omitempty" json:"env,omitempty"` // non-secret values only
	Secrets      []Secret          `yaml:"secrets,omitempty" json:"secrets,omitempty"`
	Network      Network           `yaml:"network,omitempty" json:"network,omitzero"`
	Run          string            `yaml:"run,omitempty" json:"run,omitempty"`
	Health       string            `yaml:"health,omitempty" json:"health,omitempty"`
	Verify       Verify            `yaml:"verify,omitempty" json:"verify,omitzero"`
	KnownFlaky   []string          `yaml:"known_flaky,omitempty" json:"known_flaky,omitempty"`
}

// Dependencies are services the tests need, run as sidecars that share the
// service's network namespace, so they answer on localhost.
type Dependencies struct {
	Compose  string   `yaml:"compose,omitempty" json:"compose,omitempty"`
	Services []string `yaml:"services,omitempty" json:"services,omitempty"`
}

// Secret is a declared secret: a name, never a value.
type Secret struct {
	Name    string `yaml:"name" json:"name"`
	Purpose string `yaml:"purpose,omitempty" json:"purpose,omitempty"`
	// Egress are the only hosts the real value is sent to; the sandbox's
	// proxy swaps it in on requests to them.
	Egress []string `yaml:"egress" json:"egress"`
	// NeededFor names the steps that need it: setup, build, lint, run, or
	// test:<name>. Empty means every step.
	NeededFor []string `yaml:"needed_for,omitempty" json:"needed_for,omitempty"`
}

// Network lists hosts beyond the defaults (package registries, model, MCP).
type Network struct {
	Internal []string `yaml:"internal,omitempty" json:"internal,omitempty"` // internal hosts; Cloud cannot reach them
	Egress   []string `yaml:"egress,omitempty" json:"egress,omitempty"`     // extra public hosts tests need
}

// Verify are the commands that prove a change.
type Verify struct {
	Build string            `yaml:"build,omitempty" json:"build,omitempty"`
	Lint  string            `yaml:"lint,omitempty" json:"lint,omitempty"`
	Test  map[string]string `yaml:"test,omitempty" json:"test,omitempty"` // e.g. unit, integration
}

// The patterns are repeated in schema/runtime.schema.json; the parity test
// fails if they differ.
var (
	envKeyRE     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	secretNameRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	hostRE       = regexp.MustCompile(`^(\*\.)?[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*(:[0-9]{1,5})?$`)
	imageRE      = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:@-]*$`)
)

// File is a .uigraph.yaml as far as the runtime cares.
type File struct {
	// Service is the service's name. .uigraph.yaml writes it as
	// `service: {name: x}`; the design's examples as `service: x`. Both parse.
	Service string
	Runtime *Runtime
}

// ErrNoRuntime is returned by Parse when the file has no runtime: section.
var ErrNoRuntime = errors.New("no runtime: section")

// Parse reads a .uigraph.yaml's service name and runtime section. Unknown
// keys inside runtime are errors, so a typo fails loudly rather than
// silently doing nothing; other top-level sections are other tools' business.
func Parse(b []byte) (*File, error) {
	var top map[string]yaml.Node
	if err := yaml.Unmarshal(b, &top); err != nil {
		return nil, fmt.Errorf("parse .uigraph.yaml: %w", err)
	}
	f := &File{}
	if n, ok := top["service"]; ok {
		name, err := serviceName(&n)
		if err != nil {
			return nil, err
		}
		f.Service = name
	}
	n, ok := top["runtime"]
	if !ok {
		return nil, ErrNoRuntime
	}
	rt, err := decodeStrict(&n)
	if err != nil {
		return nil, err
	}
	f.Runtime = rt
	return f, f.Validate()
}

// Load reads and parses path.
func Load(path string) (*File, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

func serviceName(n *yaml.Node) (string, error) {
	if n.Kind == yaml.MappingNode {
		var s struct {
			Name string `yaml:"name"`
		}
		if err := n.Decode(&s); err != nil {
			return "", fmt.Errorf("service: %w", err)
		}
		return s.Name, nil
	}
	var s string
	if err := n.Decode(&s); err != nil {
		return "", fmt.Errorf("service: %w", err)
	}
	return s, nil
}

func decodeStrict(n *yaml.Node) (*Runtime, error) {
	raw, err := yaml.Marshal(n)
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var rt Runtime
	if err := dec.Decode(&rt); err != nil {
		return nil, fmt.Errorf("runtime: %w", err)
	}
	return &rt, nil
}

// Validate checks the runtime section.
func (f *File) Validate() error {
	var errs []error
	if f.Service == "" {
		errs = append(errs, errors.New("service: required"))
	}
	if f.Runtime == nil {
		return errors.Join(append(errs, errors.New("runtime: required"))...)
	}
	return errors.Join(append(errs, f.Runtime.Problems()...)...)
}

// Problems lists everything wrong with the section, in a stable order.
func (rt *Runtime) Problems() []error {
	var errs []error
	if rt.Image != "" && !imageRE.MatchString(rt.Image) {
		errs = append(errs, fmt.Errorf("runtime.image %q: not an image reference", rt.Image))
	}
	for _, k := range sortedKeys(rt.Env) {
		v := rt.Env[k]
		if !envKeyRE.MatchString(k) {
			errs = append(errs, fmt.Errorf("runtime.env: bad name %q", k))
		}
		if strings.ContainsAny(v, "\n\r") {
			errs = append(errs, fmt.Errorf("runtime.env.%s: multi-line values are not supported", k))
		}
	}
	seen := map[string]bool{}
	for _, s := range rt.Secrets {
		if !secretNameRE.MatchString(s.Name) {
			errs = append(errs, fmt.Errorf("runtime.secrets: bad name %q (UPPER_SNAKE)", s.Name))
		}
		if seen[s.Name] {
			errs = append(errs, fmt.Errorf("runtime.secrets: %s declared twice", s.Name))
		}
		seen[s.Name] = true
		if _, clash := rt.Env[s.Name]; clash {
			errs = append(errs, fmt.Errorf("runtime: %s is both env and a secret", s.Name))
		}
		if len(s.Egress) == 0 {
			errs = append(errs, fmt.Errorf("runtime.secrets.%s: egress hosts required (where the proxy may send it)", s.Name))
		}
		for _, h := range s.Egress {
			if !hostRE.MatchString(h) {
				errs = append(errs, fmt.Errorf("runtime.secrets.%s.egress: bad host %q", s.Name, h))
			}
		}
	}
	for _, h := range append(append([]string{}, rt.Network.Egress...), rt.Network.Internal...) {
		if !hostRE.MatchString(h) {
			errs = append(errs, fmt.Errorf("runtime.network: bad host %q", h))
		}
	}
	for _, c := range rt.Setup {
		if strings.TrimSpace(c) == "" {
			errs = append(errs, errors.New("runtime.setup: empty command"))
		}
	}
	return errs
}

// TestCommand returns verify.test[name].
func (rt *Runtime) TestCommand(name string) (string, bool) {
	c, ok := rt.Verify.Test[name]
	return c, ok && c != ""
}

// EgressHosts is every host the sandbox may reach for this service: network
// egress plus each secret's hosts (secret hosts are where the proxy swaps the
// value in, so they must be reachable).
func (rt *Runtime) EgressHosts() []string {
	set := map[string]bool{}
	for _, h := range rt.Network.Egress {
		set[h] = true
	}
	for _, s := range rt.Secrets {
		for _, h := range s.Egress {
			set[h] = true
		}
	}
	out := make([]string, 0, len(set))
	for h := range set {
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}

// Marshal renders the section as YAML, nested under a `runtime:` key.
func (rt *Runtime) Marshal() ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(map[string]*Runtime{"runtime": rt}); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
