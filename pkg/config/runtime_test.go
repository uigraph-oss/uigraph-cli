package config

import (
	"encoding/json"
	"strings"
	"testing"
)

const fullService = "  category: Backend\n  description: d\n  repository: {provider: github, url: https://github.com/acme/x}\n  ownership: {team: t}\n"

func TestRuntimeSectionLoadsAndValidates(t *testing.T) {
	cfg, err := Load(videoRepo(t, fullService+"runtime:\n  setup: [go mod download]\n  verify:\n    test: {unit: go test ./...}\n", nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Runtime == nil || cfg.Runtime.Verify.Test["unit"] != "go test ./..." {
		t.Fatalf("runtime: %+v", cfg.Runtime)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	// Sync uploads it with the service, with the schema's own key names.
	b, _ := json.Marshal(map[string]any{"runtime": cfg.Runtime})
	if !strings.Contains(string(b), `"verify":{"test":{"unit":"go test ./..."}}`) {
		t.Errorf("json: %s", b)
	}
}

// Unlike the rest of .uigraph.yaml, an unknown runtime key is an error: a
// typo would otherwise silently drop a step.
func TestRuntimeSectionIsStrict(t *testing.T) {
	_, err := Load(videoRepo(t, fullService+"runtime:\n  verfiy: {build: make}\n", nil))
	if err == nil || !strings.Contains(err.Error(), "verfiy") {
		t.Fatalf("typo accepted: %v", err)
	}
}

func TestRuntimeSectionProblemsReported(t *testing.T) {
	cfg, err := Load(videoRepo(t, fullService+"runtime:\n  secrets: [{name: K}]\n", nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "egress hosts required") {
		t.Fatalf("validate: %v", err)
	}
}
