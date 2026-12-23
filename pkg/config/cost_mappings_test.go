package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestConfigValidate_CostMappings(t *testing.T) {
	tests := []struct {
		name, yaml, want string // want is "" for valid
	}{
		{"full", "tagKeys: [Stage, env]\nnames: {production: [blue, live], qa: []}\ncaseSensitive: true", ""},
		{"keys only", "tagKeys: [env]", ""},
		{"empty resets", "tagKeys: []", ""},
		{"misspelt keys do not reset", "tagkeys: [env]", "costMappings.environment.tagKeys is required"},
		{"names without keys", "tagKeys: []\nnames: {a: [b]}", "names needs at least one of tagKeys"},
		{"blank key", "tagKeys: [env, ' ']", "tagKeys[1] is empty"},
		{"blank value", "tagKeys: [env]\nnames: {a: ['']}", "names.a has an empty value"},
		{"value of two names", "tagKeys: [env]\nnames: {a: [Live], b: [live]}", `"live" means both "a" and "b"`},
		{"two values when case counts", "tagKeys: [env]\nnames: {a: [Live], b: [live]}\ncaseSensitive: true", ""},
		{"value that is another name", "tagKeys: [env]\nnames: {a: [b], b: []}", `"b" means both "a" and "b"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validCostTagsTestConfig()
			cfg.CostMappings = &CostMappings{Environment: &CostMapping{}}
			if err := yaml.Unmarshal([]byte(tt.yaml), cfg.CostMappings.Environment); err != nil {
				t.Fatal(err)
			}
			err := cfg.Validate()
			if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Errorf("Validate() = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestConfigValidate_CostMappingsRequireService(t *testing.T) {
	cfg := validCostTagsTestConfig()
	cfg.Service = Service{}
	cfg.CostMappings = &CostMappings{Environment: &CostMapping{TagKeys: []string{"env"}}}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "service is required to sync costMappings") {
		t.Errorf("Validate() = %v", err)
	}
}

func TestConfigValidate_CostMappingsWithoutEnvironment(t *testing.T) {
	cfg := validCostTagsTestConfig()
	cfg.CostMappings = &CostMappings{} // as from a misspelt "enviroment"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "costMappings.environment is required") {
		t.Errorf("Validate() = %v", err)
	}
}

func TestExampleConfigHasCostMappings(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "examples", "configs", ".uigraph.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.CostMappings == nil || cfg.CostMappings.Environment == nil {
		t.Fatal("no costMappings.environment")
	}
	env := cfg.CostMappings.Environment
	if want := []string{"environment", "env", "stage"}; !reflect.DeepEqual(env.TagKeys, want) {
		t.Errorf("tagKeys = %v, want %v", env.TagKeys, want)
	}
	if p := env.problems("environment"); len(p) != 0 {
		t.Errorf("problems = %v", p)
	}
}
