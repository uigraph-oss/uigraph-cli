package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// A Markdown doc can show a diagram, a video or an API operation of its service by name:
// [[diagram: Login Flow]]. The app looks names up when the doc is read, so a misspelt one would
// only show there. EmbedChecker finds it before the doc is synced. Names have to match here as
// they do in the app.

var (
	embedPattern = regexp.MustCompile(`(?i)\[\[\s*(diagram|video|api)\s*:\s*([^\[\]\n]*[^\[\]\s])\s*\]\]`)
	fenceLine    = regexp.MustCompile("^[ >]*(?:[-*+] +|[0-9]+[.)] +)?(`{3,}|~{3,})(.*)$")
	codeSpan     = regexp.MustCompile("(`+)[^`]+(`+)")
	htmlComment  = regexp.MustCompile(`(?s)<!--.*?-->`)
	looseBreaks  = regexp.MustCompile(`[^\p{L}\p{N}]+`)
	methodPath   = regexp.MustCompile(`(?i)^(get|put|post|delete|options|head|patch|trace)\s+/`)
	protoMethod  = regexp.MustCompile(`\brpc\s+(\w+)`)
	graphQLField = regexp.MustCompile(`(\w+)\s*[(:]`)
)

var httpMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

type apiOperations struct {
	api   string
	names [][]string // what each operation can be called
	// Every name in the file, of which only some are operations.
	loose bool
}

type EmbedChecker struct {
	service  string
	diagrams [][]string
	videos   [][]string
	apis     []apiOperations
	// A spec that can't be read here leaves nothing to say about operations.
	apisUnknown bool
}

func NewEmbedChecker(cfg *Config) *EmbedChecker {
	c := &EmbedChecker{service: cfg.Service.Name}
	for _, d := range cfg.ArchitectureDiagrams {
		c.diagrams = append(c.diagrams, []string{d.Name})
	}
	for _, d := range cfg.Docs {
		if d.FileType != WalkthroughFileType && d.FileType != "video" {
			continue
		}
		names := []string{d.Name, strings.TrimSuffix(d.Name, ".video.yaml")}
		if d.Video != nil {
			var head struct {
				Title string `yaml:"title"`
			}
			if yaml.Unmarshal(d.Video.Source, &head) == nil && head.Title != "" {
				names = append(names, strings.TrimSpace(head.Title))
			}
		}
		c.videos = append(c.videos, names)
	}
	for _, a := range cfg.APIs {
		ops, ok := readOperations(a)
		if !ok {
			c.apisUnknown = true
		}
		c.apis = append(c.apis, ops)
	}
	return c
}

func readOperations(a APIRef) (apiOperations, bool) {
	ops := apiOperations{api: a.Name}
	source, err := os.ReadFile(a.Path)
	if err != nil {
		return ops, false
	}
	switch a.Type {
	case "openapi":
		var spec struct {
			Paths map[string]map[string]yaml.Node `yaml:"paths"`
		}
		if yaml.Unmarshal(source, &spec) != nil || len(spec.Paths) == 0 {
			return ops, false
		}
		for path, item := range spec.Paths {
			for _, method := range httpMethods {
				node, ok := item[method]
				if !ok {
					continue
				}
				names := []string{strings.ToUpper(method) + " " + path}
				var op struct {
					OperationID string `yaml:"operationId"`
				}
				if node.Decode(&op) == nil && op.OperationID != "" {
					names = append(names, op.OperationID)
				}
				ops.names = append(ops.names, names)
			}
		}
	case "grpc":
		for _, m := range protoMethod.FindAllStringSubmatch(string(source), -1) {
			ops.names = append(ops.names, []string{m[1]})
		}
	case "graphql":
		ops.loose = true
		for _, m := range graphQLField.FindAllStringSubmatch(string(source), -1) {
			ops.names = append(ops.names, []string{m[1]})
		}
	}
	return ops, len(ops.names) > 0
}

// Check returns a warning for each name in a doc that the app won't find. Names of another
// service, as in [[diagram: Orders / Checkout Flow]], can't be checked from here.
func (c *EmbedChecker) Check(doc DocRef, content []byte) []string {
	if ext := strings.ToLower(filepath.Ext(doc.Path)); doc.FileType != "markdown" && ext != ".md" && ext != ".markdown" {
		return nil
	}
	var warnings []string
	seen := map[string]bool{}
	for _, m := range embedPattern.FindAllStringSubmatch(withoutCode(string(content)), -1) {
		kind, name := strings.ToLower(m[1]), m[2]
		if seen[kind+":"+name] {
			continue
		}
		seen[kind+":"+name] = true
		if w := c.problem(kind, name); w != "" {
			warnings = append(warnings, m[0]+": "+w)
		}
	}
	return warnings
}

func (c *EmbedChecker) problem(kind, name string) string {
	if kind == "api" && c.apisUnknown {
		return ""
	}
	if n, known := c.count(kind, name); known {
		return describeCount(kind, name, n)
	}
	// A name with a slash can start with a service's, which only the app knows.
	if !methodPath.MatchString(name) {
		for i, r := range name {
			if r != '/' {
				continue
			}
			left, right := strings.TrimSpace(name[:i]), strings.TrimSpace(name[i+1:])
			if left == "" || right == "" {
				continue
			}
			if kind == "api" && c.hasAPI(left) {
				return describeCount(kind, name, 0)
			}
			if looseKey(left) != looseKey(c.service) {
				return ""
			}
			n, _ := c.count(kind, right)
			return describeCount(kind, right, n)
		}
	}
	return describeCount(kind, name, 0)
}

func describeCount(kind, name string, n int) string {
	label := map[string]string{"diagram": "diagram", "video": "video", "api": "API operation"}[kind]
	switch n {
	case 0:
		return fmt.Sprintf("this config has no %s named %q", label, name)
	case 1:
		return ""
	}
	if kind == "api" {
		return fmt.Sprintf("%d API operations are named %q: write the API's name before it, as in [[api: API name / %s]]", n, name, name)
	}
	return fmt.Sprintf("%d %ss are named %q", n, label, name)
}

// count says how many things of this service a name means, and whether it means any.
func (c *EmbedChecker) count(kind, name string) (int, bool) {
	var all [][]string
	switch kind {
	case "diagram":
		all = c.diagrams
	case "video":
		all = c.videos
	default:
		for _, a := range c.apis {
			for _, names := range a.names {
				with := append([]string{}, names...)
				for _, n := range names {
					with = append(with, a.api+" / "+n)
				}
				all = append(all, with)
			}
		}
	}
	n := countMatches(name, all)
	if n > 1 && kind == "api" && c.hasLoose() {
		n = 1
	}
	return n, n > 0
}

func (c *EmbedChecker) hasAPI(name string) bool {
	for _, a := range c.apis {
		if looseKey(a.api) == looseKey(name) {
			return true
		}
	}
	return false
}

func (c *EmbedChecker) hasLoose() bool {
	for _, a := range c.apis {
		if a.loose {
			return true
		}
	}
	return false
}

// countMatches counts exact names, or else names that differ in case, spaces and dashes.
func countMatches(name string, all [][]string) int {
	exact, loose, key := 0, 0, looseKey(name)
	for _, names := range all {
		isExact, isLoose := false, false
		for _, n := range names {
			isExact = isExact || n == name
			isLoose = isLoose || (key != "" && looseKey(n) == key)
		}
		if isExact {
			exact++
		}
		if isLoose {
			loose++
		}
	}
	if exact > 0 {
		return exact
	}
	return loose
}

func looseKey(name string) string {
	return strings.Trim(looseBreaks.ReplaceAllString(strings.ToLower(name), "-"), "-")
}

// withoutCode drops what a doc only shows as it's typed: code blocks, code spans and comments.
func withoutCode(text string) string {
	var kept []string
	fence := ""
	for _, line := range strings.Split(text, "\n") {
		m := fenceLine.FindStringSubmatch(strings.TrimSuffix(line, "\r"))
		switch {
		case fence != "":
			if m != nil && strings.HasPrefix(m[1], fence) && strings.TrimSpace(m[2]) == "" {
				fence = ""
			}
		case m != nil && (m[1][0] == '~' || !strings.Contains(m[2], "`")):
			fence = m[1]
		default:
			kept = append(kept, line)
		}
	}
	text = htmlComment.ReplaceAllString(strings.Join(kept, "\n"), "")
	return codeSpan.ReplaceAllString(text, "")
}
