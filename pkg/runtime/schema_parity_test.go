package runtime

// This file is identical in uigraph-cli (pkg/runtime) and uigraph-sandbox
// (internal/runtime), as are schema/runtime.schema.json and testdata/schema/.
// It fails in either repo if its Go types, validation patterns or parser
// drift from the shared JSON Schema and fixtures. Edit the CLI's copy first
// (it owns the schema), then copy all three to the sandbox.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
)

type schemaNode struct {
	Type                 string                 `json:"type"`
	Properties           map[string]*schemaNode `json:"properties"`
	AdditionalProperties json.RawMessage        `json:"additionalProperties"`
	Items                *schemaNode            `json:"items"`
	Ref                  string                 `json:"$ref"`
	Pattern              string                 `json:"pattern"`
	PropertyNames        *schemaNode            `json:"propertyNames"`
	Required             []string               `json:"required"`
	Defs                 map[string]*schemaNode `json:"$defs"`
}

func loadSchema(t *testing.T) *schemaNode {
	t.Helper()
	b, err := os.ReadFile("schema/runtime.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var s schemaNode
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return &s
}

// yamlFields maps a struct's YAML names to their types.
func yamlFields(t reflect.Type) map[string]reflect.Type {
	out := map[string]reflect.Type{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		if name != "" && name != "-" {
			out[name] = f.Type
		}
	}
	return out
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// compareStruct checks that a schema object and a Go struct have the same
// fields, recursively, and that the schema rejects unknown keys as the
// parser does.
func compareStruct(t *testing.T, path string, s *schemaNode, typ reflect.Type) {
	t.Helper()
	if s.Type != "object" || string(s.AdditionalProperties) != "false" {
		t.Errorf("%s: schema must be an object with additionalProperties false", path)
	}
	fields := yamlFields(typ)
	if got, want := keys(s.Properties), keys(fields); !slices.Equal(got, want) {
		t.Errorf("%s: schema properties %v, Go fields %v", path, got, want)
		return
	}
	for name, ft := range fields {
		p := s.Properties[name]
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		switch {
		case ft.Kind() == reflect.Struct:
			compareStruct(t, path+"."+name, p, ft)
		case ft.Kind() == reflect.Slice && ft.Elem().Kind() == reflect.Struct:
			if p.Type != "array" || p.Items == nil {
				t.Errorf("%s.%s: want an array schema", path, name)
				continue
			}
			compareStruct(t, path+"."+name+"[]", p.Items, ft.Elem())
		case ft.Kind() == reflect.Slice:
			if p.Type != "array" {
				t.Errorf("%s.%s: Go list, schema %q", path, name, p.Type)
			}
		case ft.Kind() == reflect.Map:
			if p.Type != "object" {
				t.Errorf("%s.%s: Go map, schema %q", path, name, p.Type)
			}
		case ft.Kind() == reflect.String:
			if p.Type != "string" {
				t.Errorf("%s.%s: Go string, schema %q", path, name, p.Type)
			}
		}
	}
}

func TestSchemaMatchesTypes(t *testing.T) {
	compareStruct(t, "runtime", loadSchema(t), reflect.TypeOf(Runtime{}))
}

func TestSchemaPatternsMatchValidation(t *testing.T) {
	s := loadSchema(t)
	for name, c := range map[string]struct{ schema, goRE string }{
		"image":       {s.Properties["image"].Pattern, imageRE.String()},
		"env name":    {s.Properties["env"].PropertyNames.Pattern, envKeyRE.String()},
		"secret name": {s.Properties["secrets"].Items.Properties["name"].Pattern, secretNameRE.String()},
		"host":        {s.Defs["host"].Pattern, hostRE.String()},
	} {
		if c.schema != c.goRE {
			t.Errorf("%s: schema %q, Go %q", name, c.schema, c.goRE)
		}
	}
	if got := s.Properties["secrets"].Items.Required; !slices.Equal(got, []string{"name", "egress"}) {
		t.Errorf("secret required = %v", got)
	}
}

func fixtures(t *testing.T, kind string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("testdata", "schema", kind, "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no %s fixtures: %v", kind, err)
	}
	return files
}

func TestSchemaFixtures(t *testing.T) {
	for _, f := range fixtures(t, "valid") {
		if _, err := Load(f); err != nil {
			t.Errorf("%s rejected: %v", filepath.Base(f), err)
		}
	}
	for _, f := range fixtures(t, "invalid") {
		if _, err := Load(f); err == nil {
			t.Errorf("%s accepted", filepath.Base(f))
		}
	}
}
