package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoad(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantErr bool
	}{
		{
			name: "valid config",
			content: `version: 1
service:
  name: Test Service
  category: Backend
  description: Test description
  repository:
    provider: github
    url: https://github.com/test/repo
`,
			wantErr: false,
		},
		{
			name:    "invalid yaml",
			content: `invalid: yaml: content:`,
			wantErr: true,
		},
		{
			name:    "empty file",
			content: "",
			wantErr: false, // yaml.Unmarshal doesn't error on empty
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create temp file
			tmpDir := t.TempDir()
			tmpFile := filepath.Join(tmpDir, ".uigraph.yaml")
			if err := os.WriteFile(tmpFile, []byte(tt.content), 0644); err != nil {
				t.Fatal(err)
			}

			_, err := Load(tmpFile)
			if (err != nil) != tt.wantErr {
				t.Errorf("Load() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestLoadNonExistent(t *testing.T) {
	_, err := Load("nonexistent.yaml")
	if err == nil {
		t.Error("Load() should return error for non-existent file")
	}
}

func TestConfigValidate(t *testing.T) {
	tests := []struct {
		name    string
		config  Config
		wantErr bool
		errMsg  string
	}{
		{
			name: "valid config",
			config: Config{
				Version: 1,
				Service: Service{
					Name:        "Test Service",
					Category:    "Backend",
					Description: "Test description",
					Repository: Repository{
						Provider: "github",
						URL:      "https://github.com/test/repo",
					},
					Ownership: Ownership{Team: "platform"},
				},
			},
			wantErr: false,
		},
		{
			name: "invalid version",
			config: Config{
				Version: 2,
			},
			wantErr: true,
			errMsg:  "unsupported config version",
		},
		{
			name: "no service, maps only",
			config: Config{
				Version: 1,
				Maps: []MapRef{
					{
						Name: "Checkout",
						Frames: []FrameRef{
							{
								Name: "Cart",
								FocalPoints: []FocalPointRef{
									{Name: "Total", X: 10, Y: 20},
								},
							},
						},
					},
				},
			},
			wantErr: false,
		},
		{
			name: "no service, apis present",
			config: Config{
				Version: 1,
				APIs:    []APIRef{{Name: "test-api", Type: "openapi", Path: "spec.yaml"}},
			},
			wantErr: true,
			errMsg:  "service is required to sync apis",
		},
		{
			name: "no service, docs present",
			config: Config{
				Version: 1,
				Docs:    []DocRef{{Name: "readme", Path: "README.md"}},
			},
			wantErr: true,
			errMsg:  "service is required to sync docs",
		},
		{
			name: "missing service category",
			config: Config{
				Version: 1,
				Service: Service{Name: "Test Service"},
			},
			wantErr: true,
			errMsg:  "service.category is required",
		},
		{
			name: "invalid repository provider",
			config: Config{
				Version: 1,
				Service: Service{
					Name:        "Test Service",
					Category:    "Backend",
					Description: "Test",
					Repository: Repository{
						Provider: "invalid",
						URL:      "https://example.com",
					},
				},
			},
			wantErr: true,
			errMsg:  "must be one of: github, gitlab, bitbucket",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && tt.errMsg != "" {
				if !contains(err.Error(), tt.errMsg) {
					t.Errorf("Validate() error message = %v, want to contain %v", err.Error(), tt.errMsg)
				}
			}
		})
	}
}

func TestConfigValidateAPIs(t *testing.T) {
	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "test.yaml")
	if err := os.WriteFile(tmpFile, []byte("test"), 0644); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		apis    []APIRef
		wantErr bool
		errMsg  string
	}{
		{
			name: "valid api",
			apis: []APIRef{
				{Name: "test-api", Type: "openapi", Path: tmpFile},
			},
			wantErr: false,
		},
		{
			name: "missing api name",
			apis: []APIRef{
				{Type: "openapi", Path: tmpFile},
			},
			wantErr: true,
			errMsg:  "apis[0].name is required",
		},
		{
			name: "invalid api type",
			apis: []APIRef{
				{Name: "test-api", Type: "invalid", Path: tmpFile},
			},
			wantErr: true,
			errMsg:  "must be one of: openapi, graphql, grpc",
		},
		{
			name: "missing api path",
			apis: []APIRef{
				{Name: "test-api", Type: "openapi"},
			},
			wantErr: true,
			errMsg:  "apis[0].path is required",
		},
		{
			name: "non-existent file",
			apis: []APIRef{
				{Name: "test-api", Type: "openapi", Path: "nonexistent.yaml"},
			},
			wantErr: true,
			errMsg:  "file does not exist",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{
				Version: 1,
				Service: Service{
					Name:        "Test Service",
					Category:    "Backend",
					Description: "Test",
					Repository: Repository{
						Provider: "github",
						URL:      "https://github.com/test/repo",
					},
					Ownership: Ownership{Team: "platform"},
				},
				APIs: tt.apis,
			}

			err := cfg.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && tt.errMsg != "" {
				if !contains(err.Error(), tt.errMsg) {
					t.Errorf("Validate() error message = %v, want to contain %v", err.Error(), tt.errMsg)
				}
			}
		})
	}
}

func TestConfigValidateDependencies(t *testing.T) {
	validService := Service{
		Name:        "Test Service",
		Category:    "Backend",
		Description: "Test",
		Repository:  Repository{Provider: "github", URL: "https://github.com/test/repo"},
		Ownership:   Ownership{Team: "platform"},
	}
	tests := []struct {
		name    string
		deps    []DependencyRef
		wantErr bool
		errMsg  string
	}{
		{
			name: "valid dependencies",
			deps: []DependencyRef{
				{Name: "payments", Service: "stripe", Direction: "downstream", Type: "http", Criticality: "hard", APIGroupName: "payments-api", APIEndpointNames: []string{"CreatePayment"}},
				{Name: "orders-store", Service: "orders-db", Direction: "downstream", Type: "database", Criticality: "soft", DatabaseName: "orders"},
				{Name: "storefront-inbound", Service: "storefront", Direction: "upstream", Criticality: "soft"},
				{Name: "unknown", Service: "external", Direction: "downstream", Criticality: "soft"},
			},
		},
		{name: "missing name", deps: []DependencyRef{{Service: "stripe", Direction: "downstream", Type: "http", Criticality: "hard", APIGroupName: "payments-api"}}, wantErr: true, errMsg: "dependencies[0].name is required"},
		{name: "missing direction", deps: []DependencyRef{{Name: "payments", Service: "stripe", Type: "http", Criticality: "hard"}}, wantErr: true, errMsg: "dependencies[0].direction is required"},
		{name: "invalid direction", deps: []DependencyRef{{Name: "payments", Service: "stripe", Direction: "up", Type: "http", Criticality: "hard"}}, wantErr: true, errMsg: "dependencies[0].direction must be one of"},
		{name: "invalid type", deps: []DependencyRef{{Name: "payments", Service: "stripe", Direction: "downstream", Type: "rest", Criticality: "hard"}}, wantErr: true, errMsg: "dependencies[0].type must be one of"},
		{name: "invalid criticality", deps: []DependencyRef{{Name: "events", Service: "sns", Direction: "downstream", Type: "http", Criticality: "optional"}}, wantErr: true, errMsg: "dependencies[0].criticality must be one of"},
		{name: "missing service", deps: []DependencyRef{{Name: "events", Direction: "downstream", Criticality: "hard"}}, wantErr: true, errMsg: "dependencies[0].service is required"},
		{name: "self dependency", deps: []DependencyRef{{Name: "self", Service: "Test Service", Direction: "downstream", Criticality: "hard"}}, wantErr: true, errMsg: "dependencies[0].service must not reference the current service"},
		{name: "duplicate name", deps: []DependencyRef{{Name: "dup", Service: "svc-a", Direction: "downstream", Criticality: "hard"}, {Name: "dup", Service: "svc-b", Direction: "downstream", Type: "http", Criticality: "soft", APIGroupName: "api"}}, wantErr: true, errMsg: "dependencies[1].name must be unique"},
		{name: "empty api endpoint name rejected", deps: []DependencyRef{{Name: "payments", Service: "stripe", Direction: "downstream", Type: "http", Criticality: "hard", APIGroupName: "payments-api", APIEndpointNames: []string{""}}}, wantErr: true, errMsg: "dependencies[0].apiEndpointNames[0] is required"},
		{name: "duplicate api endpoint name rejected", deps: []DependencyRef{{Name: "payments", Service: "stripe", Direction: "downstream", Type: "http", Criticality: "hard", APIGroupName: "payments-api", APIEndpointNames: []string{"op1", "op1"}}}, wantErr: true, errMsg: "dependencies[0].apiEndpointNames[1] must be unique"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{Version: 1, Service: validService, Dependencies: tt.deps}
			err := cfg.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && !contains(err.Error(), tt.errMsg) {
				t.Errorf("Validate() error message = %v, want to contain %v", err.Error(), tt.errMsg)
			}
		})
	}
}

func TestConfigValidateReportsEveryProblem(t *testing.T) {
	cfg := Config{
		Version: 2,
		Service: Service{Name: "Test Service"},
		APIs:    []APIRef{{Type: "soap"}},
	}

	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate() = nil, want error")
	}

	want := []string{
		"unsupported config version: 2 (expected 1)",
		"service.category is required",
		"service.description is required",
		"service.repository.provider is required",
		"service.repository.url is required",
		"service.ownership.team is required",
		"apis[0].name is required",
		"apis[0].type must be one of: openapi, graphql, grpc",
		"apis[0].path is required",
	}
	for _, msg := range want {
		if !contains(err.Error(), msg) {
			t.Errorf("Validate() error = %v, want to contain %q", err, msg)
		}
	}

	problems, ok := err.(ValidationErrors)
	if !ok {
		t.Fatalf("Validate() error type = %T, want ValidationErrors", err)
	}
	if len(problems) != len(want) {
		t.Errorf("Validate() reported %d problems, want %d", len(problems), len(want))
	}
}

func TestConfigValidateSingleProblemIsUnwrapped(t *testing.T) {
	cfg := Config{Version: 2}

	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate() = nil, want error")
	}
	want := "unsupported config version: 2 (expected 1)"
	if err.Error() != want {
		t.Errorf("Validate() error = %q, want %q", err.Error(), want)
	}
}

func TestLoadRestatesInvalidValues(t *testing.T) {
	tmpFile := filepath.Join(t.TempDir(), ".uigraph.yaml")
	content := `version: one
service:
  name: Test Service
  labels: not-a-list
`
	if err := os.WriteFile(tmpFile, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := Load(tmpFile)
	if err == nil {
		t.Fatal("Load() = nil, want error")
	}
	for _, msg := range []string{
		`line 1: expected a whole number, got text "one"`,
		`line 4: expected a list, got text "not-a-list"`,
	} {
		if !contains(err.Error(), msg) {
			t.Errorf("Load() error = %v, want to contain %q", err, msg)
		}
	}
}

func TestLoadReportsMissingAndMalformedFiles(t *testing.T) {
	tmpDir := t.TempDir()
	missing := filepath.Join(tmpDir, "gone.yaml")

	_, err := Load(missing)
	if err == nil || !contains(err.Error(), "config file not found: "+missing) {
		t.Errorf("Load() error = %v, want not-found message", err)
	}

	broken := filepath.Join(tmpDir, ".uigraph.yaml")
	if err := os.WriteFile(broken, []byte("version: 1\nservice:\n name: a\n  bad: indent\n"), 0644); err != nil {
		t.Fatal(err)
	}
	_, err = Load(broken)
	if err == nil || !contains(err.Error(), broken+" is not valid YAML: line 4:") {
		t.Errorf("Load() error = %v, want syntax-error message", err)
	}
}

func TestConfigValidateArchitectureDiagrams(t *testing.T) {
	tmpDir := t.TempDir()
	mmdFile := filepath.Join(tmpDir, "diagram.mmd")
	if err := os.WriteFile(mmdFile, []byte("flowchart LR\n a-->b"), 0644); err != nil {
		t.Fatal(err)
	}

	validService := Service{
		Name:        "Test Service",
		Category:    "Backend",
		Description: "Test",
		Repository:  Repository{Provider: "github", URL: "https://github.com/test/repo"},
		Ownership:   Ownership{Team: "platform"},
	}

	tests := []struct {
		name     string
		diagrams []ArchDiagramRef
		wantErr  bool
		errMsg   string
	}{
		{
			name: "valid diagrams",
			diagrams: []ArchDiagramRef{
				{Name: "Checkout Flow", Path: mmdFile},
				{Name: "Payment Flow", Path: mmdFile},
			},
			wantErr: false,
		},
		{
			name: "duplicate diagram name exact match",
			diagrams: []ArchDiagramRef{
				{Name: "Checkout Flow", Path: mmdFile},
				{Name: "Checkout Flow", Path: mmdFile},
			},
			wantErr: true,
			errMsg:  "is a duplicate",
		},
		{
			name: "duplicate diagram name case-insensitive",
			diagrams: []ArchDiagramRef{
				{Name: "Checkout Flow", Path: mmdFile},
				{Name: "checkout flow", Path: mmdFile},
			},
			wantErr: true,
			errMsg:  "is a duplicate",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{Version: 1, Service: validService, ArchitectureDiagrams: tt.diagrams}
			err := cfg.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && !contains(err.Error(), tt.errMsg) {
				t.Errorf("Validate() error message = %v, want to contain %v", err.Error(), tt.errMsg)
			}
		})
	}
}

func TestLoad_ArchitectureDiagramAutoLayout(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".uigraph.yaml")
	yaml := `version: 1
architectureDiagrams:
  - name: Default
    path: a.mmd
  - name: Off
    path: b.mmd
    autoLayout: false
  - name: On
    path: c.mmd
    autoLayout: true
`
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}

	d := cfg.ArchitectureDiagrams
	if d[0].AutoLayout != nil {
		t.Errorf("a missing autoLayout should stay unset, got %t", *d[0].AutoLayout)
	}
	if d[1].AutoLayout == nil || *d[1].AutoLayout {
		t.Error("autoLayout: false was not read")
	}
	if d[2].AutoLayout == nil || !*d[2].AutoLayout {
		t.Error("autoLayout: true was not read")
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(substr) == 0 ||
		(len(s) > 0 && len(substr) > 0 && stringContains(s, substr)))
}

func stringContains(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
