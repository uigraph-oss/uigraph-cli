package config

import (
	"strings"
	"testing"
)

func TestVideoStyle(t *testing.T) {
	const ref = "1b4e28ba-2fa1-11d2-883f-0016d3cca427:light"
	for name, c := range map[string]struct{ in, style, want string }{
		"flow":         {"video: { style: fernway, format: '16:9' } # look\n", "fernway", "video: { style: \"" + ref + "\", format: '16:9' } # look\n"},
		"block":        {"video:\n  style: fernway # brand\n", "fernway", "video:\n  style: \"" + ref + "\" # brand\n"},
		"with a space": {"video: { style: Fernway Print }\n", "Fernway Print", "video: { style: \"" + ref + "\" }\n"},
		"quoted":       {"video: { style: 'fernway:light' }\n", "fernway:light", "video: { style: \"" + ref + "\" }\n"},
		"anchor":       {"x-look: &l { style: &s fernway }\nvideo: *l\n", "fernway", "x-look: &l { style: &s \"" + ref + "\" }\nvideo: *l\n"},
		// Settings, not the name of a style.
		"other styles": {"style: { background: { kind: grid } }\nscenes: [{ style: graphite }]\n", "", ""},
		"settings":     {"video: { style: { a: b } }\n", "", ""},
		"empty":        {"video: { style: }\n", "", ""},
		"tilde":        {"video: { style: ~ }\n", "", ""},
		"a number":     {"video: { style: 2026 }\n", "2026", "video: { style: \"" + ref + "\" }\n"},
		"no video":     {"title: x\n", "", ""},
		"a list":       {"video: [style]\n", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			v := scanVideo("tour.yaml", t.TempDir(), []byte(c.in))
			if v.Style != c.style || len(v.Problems) != 0 {
				t.Fatalf("style %q, want %q; problems %v", v.Style, c.style, v.Problems)
			}
			if out, _, _ := v.Resolved(nil); string(out) != c.in {
				t.Errorf("changed before it was looked up:\n%s", out)
			}
			if c.style == "" {
				return
			}
			v.StyleRef = c.style
			if out, _, _ := v.Resolved(nil); string(out) != c.in {
				t.Errorf("a built-in style was rewritten:\n%s", out)
			}
			v.StyleRef = ref
			if out, _, _ := v.Resolved(nil); string(out) != c.want {
				t.Errorf("got\n%s\nwant\n%s", out, c.want)
			}
		})
	}
}

func TestVideoStyleOverSeveralLines(t *testing.T) {
	v := scanVideo("tour.yaml", t.TempDir(), []byte("video:\n  style: >-\n    fernway\n"))
	if len(v.Problems) != 1 || !strings.Contains(v.Problems[0], "tour.yaml:2: write the style's name on one line") {
		t.Fatalf("problems: %v", v.Problems)
	}
}

// Images and the style are swapped together, whichever comes first.
func TestVideoStyleBesideImages(t *testing.T) {
	_, v := loadVideo(t, "a: { image: ./a.png }\nvideo: { style: fernway }\nb: { image: ./a.png }\n", map[string]string{"videos/a.png": png})
	v.StyleRef = "id"
	want := "a: { image: \"asset:file_1\" }\nvideo: { style: \"id\" }\nb: { image: \"asset:file_1\" }\n"
	if got := rewrite(t, v); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}
