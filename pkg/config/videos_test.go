package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func videoRepo(t *testing.T, config string, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := filepath.Join(root, ".uigraph.yaml")
	if err := os.WriteFile(cfg, []byte("version: 1\nservice:\n  name: Svc\n"+config), 0o644); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestVideosSectionListsPaths(t *testing.T) {
	cfg, err := Load(videoRepo(t, "videos:\n  - tours/checkout.yaml\n  - login.video.yaml\n  - plain.yml\n", map[string]string{
		"tours/checkout.yaml": "title: How checkout works\ndescription: Cart to receipt.\nscenes: []\n",
		"login.video.yaml":    "scenes: []\n",
		"plain.yml":           "title: Plain\n",
		"other.video.yaml":    "title: Not listed\n", // not listed, so not synced
	}))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range cfg.Docs {
		if d.FileType != WalkthroughFileType {
			t.Errorf("%s has file type %q", d.Name, d.FileType)
		}
		names = append(names, d.Name)
	}
	if got := strings.Join(names, ","); got != "How checkout works,login,Plain" {
		t.Fatalf("docs = %s", got)
	}
	if cfg.Docs[0].Description != "Cart to receipt." {
		t.Errorf("description = %q", cfg.Docs[0].Description)
	}
}

func TestNoVideosSectionSyncsNoVideos(t *testing.T) {
	cfg, err := Load(videoRepo(t, "", map[string]string{".uigraph/videos/login.video.yaml": "title: Login\n"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Docs) != 0 {
		t.Fatalf("docs: %+v", cfg.Docs)
	}
}

func TestVideoThatDoesNotExistIsAnError(t *testing.T) {
	_, err := Load(videoRepo(t, "videos:\n  - nope.yaml\n", nil))
	if err == nil || !strings.Contains(err.Error(), "videos[0] file not found") {
		t.Fatalf("err = %v", err)
	}
}

func TestVideoEntries(t *testing.T) {
	files := map[string]string{
		"tour/video.yaml":  "title: Tour\nscenes: []\n",
		"tour/design.yaml": "scenes:\n  a: { image: ./nope.png }\n",
		"tour/bad.yaml":    "a: [\n",
		"tour/asks.yaml":   "steps: [Paid already?, Refund]\n",
	}
	cfg, err := Load(videoRepo(t, "videos:\n  - path: tour/video.yaml\n    designPath: tour/design.yaml\n    name: The tour\n  - path: tour/video.yaml\n", files))
	if err != nil {
		t.Fatal(err)
	}
	d := cfg.Docs[0]
	if d.Name != "The tour" || d.Video.RepoPath != "tour/video.yaml" || d.Video.Design.RepoPath != "tour/design.yaml" {
		t.Fatalf("%+v %+v", d, d.Video)
	}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "design.yaml:2: image") {
		t.Errorf("a design file's missing image: %v", err)
	}

	for entry, want := range map[string]string{
		"{ path: tour/video.yaml, designPath: nope.yaml }":     "videos[0] design file not found",
		"{ path: tour/video.yaml, designPath: tour/bad.yaml }": "bad.yaml is not valid YAML",
		"tour/asks.yaml": `Put quotes around text with a "?"`,
		"{ path: tour/video.yaml, design: tour/design.yaml }": `.uigraph.yaml, line 5: a video has no "design": it takes name, path and designPath`,
		"{ name: Tour }":    "videos[0] is empty",
		"[tour/video.yaml]": "write a video as its path",
	} {
		if _, err := Load(videoRepo(t, "videos:\n  - "+entry+"\n", files)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", entry, err, want)
		}
	}
}

func TestVideoPathsAreFromTheRepository(t *testing.T) {
	root := t.TempDir()
	service := filepath.Join(root, "services", "web")
	for _, dir := range []string{filepath.Join(root, ".git"), service} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{
		".uigraph.yaml": "version: 1\nservice:\n  name: Web\nvideos:\n  - tour.yaml\n", "tour.yaml": "title: Tour\n",
	} {
		if err := os.WriteFile(filepath.Join(service, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := Load(filepath.Join(service, ".uigraph.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Docs[0].Video.RepoPath; got != "services/web/tour.yaml" {
		t.Fatalf("path %q", got)
	}
}
