package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const (
	png  = "\x89PNG\r\n\x1a\nquote"
	png2 = "\x89PNG\r\n\x1a\nother"
	jpg  = "\xff\xd8\xff\xe0photo"
)

// loadVideo loads a repo whose only video is videos/tour.yaml.
func loadVideo(t *testing.T, video string, files map[string]string) (*Config, *VideoFile) {
	t.Helper()
	all := map[string]string{"videos/tour.yaml": video}
	for k, v := range files {
		all[k] = v
	}
	cfg, err := Load(videoRepo(t, "videos:\n  - videos/tour.yaml\n", all))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Docs[0].Video == nil {
		t.Fatal("the video was not scanned")
	}
	return cfg, cfg.Docs[0].Video
}

// rewrite gives every image the ID file_<n>, in the order they were found.
func rewrite(t *testing.T, v *VideoFile) string {
	t.Helper()
	if len(v.Problems) > 0 {
		t.Fatalf("problems: %v", v.Problems)
	}
	ids := map[string]string{}
	for i, img := range v.Images {
		ids[img.Hash] = "file_" + string(rune('1'+i))
	}
	out, _, err := v.Resolved(ids)
	if err != nil {
		t.Fatal(err)
	}
	var parsed any
	if err := yaml.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("rewritten YAML does not parse: %v\n%s", err, out)
	}
	return string(out)
}

func TestVideoImageRewrites(t *testing.T) {
	files := map[string]string{
		"videos/a.png": png, "videos/b.png": png2, "videos/my shot.png": png, "videos/it's.png": png,
		"videos/日本.png": png, "videos/logo.svg": "<?xml version=\"1.0\"?><svg/>", "maps/quote.png": png,
	}
	for name, c := range map[string]struct{ in, want string }{
		"plain":           {"image: ./a.png\n", "image: \"asset:file_1\"\n"},
		"no dot":          {"image: a.png\n", "image: \"asset:file_1\"\n"},
		"single quotes":   {"image: './a.png'\n", "image: \"asset:file_1\"\n"},
		"double quotes":   {"image: \"./a.png\"\n", "image: \"asset:file_1\"\n"},
		"escaped quote":   {"image: './it''s.png' # x\n", "image: \"asset:file_1\" # x\n"},
		"escaped double":  {"image: \"./\\u0061.png\"\n", "image: \"asset:file_1\"\n"},
		"spaces":          {"image: ./my shot.png\n", "image: \"asset:file_1\"\n"},
		"no last newline": {"image: ./a.png", "image: \"asset:file_1\""},
		"comment kept":    {"# top\nimage: ./a.png # the quote\n", "# top\nimage: \"asset:file_1\" # the quote\n"},
		"CRLF":            {"title: x\r\nimage: ./a.png\r\nsay: y\r\n", "title: x\r\nimage: \"asset:file_1\"\r\nsay: y\r\n"},
		"BOM":             {"\ufeffimage: ./a.png\n", "\ufeffimage: \"asset:file_1\"\n"},
		"tag":             {"image: !!str ./a.png\n", "image: !!str \"asset:file_1\"\n"},
		"anchor used twice": {
			"x-shot: &shot ./a.png\nscenes:\n  - image: *shot\n  - image: *shot\n",
			"x-shot: &shot \"asset:file_1\"\nscenes:\n  - image: *shot\n  - image: *shot\n",
		},
		"anchored in place": {"a: { image: &s './a.png' }\nb: { image: *s }\n", "a: { image: &s \"asset:file_1\" }\nb: { image: *s }\n"},
		"merge key":         {"x: &x { image: ./a.png }\ny: { <<: *x, title: t }\n", "x: &x { image: \"asset:file_1\" }\ny: { <<: *x, title: t }\n"},
		"flow with others":  {"images: [{ image: ./a.png, caption: é }, { image: ./b.png }]\n", "images: [{ image: \"asset:file_1\", caption: é }, { image: \"asset:file_2\" }]\n"},
		"after wide text":   {"a: { caption: 日本語 🎬, image: ./日本.png }\n", "a: { caption: 日本語 🎬, image: \"asset:file_1\" }\n"},
		"after U+2028":      {"say: \"one\u2028two\"\nimage: ./a.png\n", "say: \"one\u2028two\"\nimage: \"asset:file_1\"\n"},
		"after U+0085":      {"say: \"one\u0085two\"\nimage: ./a.png\n", "say: \"one\u0085two\"\nimage: \"asset:file_1\"\n"},
		"after a block":     {"say: |\n  image: ./a.png\n\nimage: ./a.png\n", "say: |\n  image: ./a.png\n\nimage: \"asset:file_1\"\n"},
		"logo":              {"brand: { logo: ./logo.svg }\n", "brand: { logo: \"asset:file_1\" }\n"},
		"nested logo":       {"style:\n  logo:\n    image: ./logo.svg\n    show: all\n", "style:\n  logo:\n    image: \"asset:file_1\"\n    show: all\n"},
		"beside the config": {"image: ./maps/quote.png\n", "image: \"asset:file_1\"\n"},
		"parent folder":     {"image: ../maps/quote.png\n", "image: \"asset:file_1\"\n"},
		"same file, two paths": {
			"a: { image: ./a.png }\nb: { image: ../videos/a.png }\n",
			"a: { image: \"asset:file_1\" }\nb: { image: \"asset:file_1\" }\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, v := loadVideo(t, c.in, files)
			if got := rewrite(t, v); got != c.want {
				t.Errorf("got\n%s\nwant\n%s", got, c.want)
			}
		})
	}
}

func TestVideoFileWinsOverConfigFolder(t *testing.T) {
	_, v := loadVideo(t, "image: ./a.png\n", map[string]string{"videos/a.png": png, "a.png": png2})
	if len(v.Images) != 1 || string(v.Images[0].Content) != png {
		t.Fatalf("images: %+v", v.Images)
	}
}

// Same content is one upload, and different content is not.
func TestVideoImagesUploadOnce(t *testing.T) {
	_, v := loadVideo(t, "scenes:\n- image: ./a.png\n- image: ./copy.png\n- image: ./a.png\n- image: ./b.jpg\n",
		map[string]string{"videos/a.png": png, "videos/copy.png": png, "videos/b.jpg": jpg})
	if len(v.Images) != 2 {
		t.Fatalf("%d images, want 2", len(v.Images))
	}
}

func TestVideoValuesThatAreNotLocalImages(t *testing.T) {
	for _, in := range []string{
		"image: https://example.com/a.png\n",
		"image: HTTPS://example.com/a.png\n",
		"image: //cdn.example.com/a.png\n",
		"image: asset:file_abc\n",
		"image: sample:settings\n",
		"image: data:image/png;base64,AAAA\n",
		"image: '{{shot}}.png'\n",
		"image: $brand\n",
		"image: hero\n",
		"image: ''\n",
		"image:\n",
		"thumbnail: 16.9\n",
		"thumbnail: '16.9s'\n",
		"thumbnail: asset:file_abc\n",
		"thumbnail: { template: title, title: ./a.png }\n",
		"scenes: [{ thumbnail: ./a.png }]\n",
		"image: { required: true }\n",
		"say: ./a.png\n",
		"steps: [{ table: products, values: { image: products/1.png } }]\n",
		"stops: [{ table: products, row: { image: products/1.png, logo: x.svg } }]\n",
		"not: [valid\n",
		"",
	} {
		v := scanVideo("tour.yaml", t.TempDir(), []byte(in))
		if len(v.Images)+len(v.Problems)+len(v.Warnings) != 0 {
			t.Errorf("%q: %+v", in, v)
		}
		if out, _, err := v.Resolved(nil); err != nil || string(out) != in {
			t.Errorf("%q changed to %q (%v)", in, out, err)
		}
	}
}

func TestVideoImageProblems(t *testing.T) {
	big := png + strings.Repeat("x", maxVideoImageBytes)
	files := map[string]string{
		"videos/doc.pdf": "%PDF-1.7", "videos/empty.png": "", "videos/text.png": "hello", "videos/big.png": big,
		"videos/page.svg": "<html></html>", "videos/dir.png/keep": "x", "videos/a.png": png,
		"videos/lfs.png": "version https://git-lfs.github.com/spec/v1\noid sha256:0\nsize 1\n",
	}
	for name, c := range map[string]struct{ in, want string }{
		"missing":           {"title: x\nimage: ./nope.png\n", "tour.yaml:2: image \"./nope.png\" was not found"},
		"link, no scheme":   {"image: example.com/a.png\n", "a link needs https://"},
		"unsupported type":  {"image: ./doc.pdf\n", "must be a .png"},
		"empty":             {"image: ./empty.png\n", "is empty"},
		"not an image":      {"image: ./text.png\n", "is not an image"},
		"svg without svg":   {"image: ./page.svg\n", "is not an image"},
		"too big":           {"image: ./big.png\n", "the limit is 8 MB"},
		"folder":            {"image: ./dir.png\n", "is not a file"},
		"git lfs pointer":   {"image: ./lfs.png\n", "git lfs pull"},
		"outside the repo":  {"image: ../../secret.png\n", "is outside the repository"},
		"over several rows": {"image: >-\n  ./a.png\n", "on one line"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := videoRepo(t, "videos:\n  - videos/tour.yaml\n", files)
			root := filepath.Dir(cfg)
			write := func(p, body string) {
				if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			write(filepath.Join(root, "videos/tour.yaml"), c.in)
			write(filepath.Join(filepath.Dir(root), "secret.png"), png)
			loaded, err := Load(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err := loaded.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("Validate() = %v, want %q", err, c.want)
			}
		})
	}
}

// Every problem is reported at once, each at its own line.
func TestVideoImageProblemsAreAllReported(t *testing.T) {
	cfg, _ := loadVideo(t, "scenes:\n- image: ./one.png\n- image: ./two.png\n", nil)
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "tour.yaml:2") || !strings.Contains(err.Error(), "tour.yaml:3") {
		t.Fatalf("Validate() = %v", err)
	}
}

func TestVideoImageSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges")
	}
	cfg := videoRepo(t, "videos:\n  - tour.yaml\n", map[string]string{"tour.yaml": "scenes:\n- image: ./in.png\n- image: ./out.png\n", "a.png": png})
	root := filepath.Dir(cfg)
	outside := filepath.Join(t.TempDir(), "x.png")
	if err := os.WriteFile(outside, []byte(png), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, to := range map[string]string{"in.png": filepath.Join(root, "a.png"), "out.png": outside} {
		if err := os.Symlink(to, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := Load(cfg)
	if err != nil {
		t.Fatal(err)
	}
	v := loaded.Docs[0].Video
	if len(v.Images) != 1 || len(v.Problems) != 1 || !strings.Contains(v.Problems[0], "out.png") {
		t.Fatalf("images %d, problems %v", len(v.Images), v.Problems)
	}
}

// A service of a monorepo can show an image kept elsewhere in the same repository.
func TestVideoImagesCanBeSharedInARepository(t *testing.T) {
	repo := t.TempDir()
	for name, body := range map[string]string{
		".git/HEAD": "ref: x", "shared/logo.svg": "<svg/>",
		"svc/tour.yaml":     "image: ../shared/logo.svg\n",
		"svc/.uigraph.yaml": "version: 1\nservice:\n  name: Svc\nvideos:\n  - tour.yaml\n",
	} {
		p := filepath.Join(repo, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := Load(filepath.Join(repo, "svc", ".uigraph.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if v := cfg.Docs[0].Video; len(v.Images) != 1 || len(v.Problems) != 0 {
		t.Fatalf("images %d, problems %v", len(v.Images), v.Problems)
	}
}

func TestVideoImageWarnings(t *testing.T) {
	embedded := "data:image/jpeg;base64," + strings.Repeat("A", embeddedImageWarnBytes)
	for name, c := range map[string]struct{ in, want string }{
		"embedded, once for both uses": {"x-shot: &shot " + embedded + "\nscenes:\n  - image: *shot\n  - image: *shot\n", "tour.yaml:1: an image is written into the YAML"},
		"absolute":                     {"image: /Users/me/a.png\n", "use a path relative to the video"},
		"file link":                    {"image: file:///Users/me/a.png\n", "use a path relative to the video"},
		"windows":                      {"image: 'C:\\shots\\a.png'\n", "use a path relative to the video"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, v := loadVideo(t, c.in, nil)
			if len(v.Warnings) != 1 || !strings.Contains(v.Warnings[0], c.want) {
				t.Fatalf("warnings: %.200v", v.Warnings)
			}
			// The fixture's service is incomplete, so only what is said of the video counts.
			if err := cfg.Validate(); err != nil && strings.Contains(err.Error(), "tour.yaml") {
				t.Errorf("a warning stopped the sync: %v", err)
			}
			if out := rewrite(t, v); out != c.in {
				t.Error("the YAML changed")
			}
		})
	}
}

// A walkthrough listed under docs, the older way, gets the same treatment. Other docs don't.
func TestVideoImagesInDocsSection(t *testing.T) {
	cfg := videoRepo(t, "", map[string]string{"tour.yaml": "image: ./a.png\n", "a.png": png})
	root := filepath.Dir(cfg)
	body := "version: 1\nservice:\n  name: Svc\ndocs:\n" +
		"  - { name: Tour, path: '" + filepath.Join(root, "tour.yaml") + "', fileType: walkthrough }\n" +
		"  - { name: Notes, path: '" + filepath.Join(root, "tour.yaml") + "', fileType: other }\n"
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if v := loaded.Docs[0].Video; v == nil || len(v.Images) != 1 {
		t.Errorf("walkthrough: %+v", v)
	}
	if loaded.Docs[1].Video != nil {
		t.Error("a doc that is not a video was scanned")
	}
}

func TestWithAssetsNeedsEveryID(t *testing.T) {
	_, v := loadVideo(t, "title: x\nimage: ./a.png\n", map[string]string{"videos/a.png": png})
	if _, _, err := v.Resolved(nil); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("err = %v", err)
	}
}
