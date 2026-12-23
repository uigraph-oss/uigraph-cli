package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const (
	// maxVideoImageBytes matches what the video studio accepts.
	maxVideoImageBytes = 8 << 20
	// embeddedImageWarnBytes is where an image written into the YAML starts to drown the video
	// around it. A small inline logo stays under it.
	embeddedImageWarnBytes = 32 << 10
)

// VideoFile is a video's YAML and what it names that the app knows by an ID: the local images it
// shows, which sync uploads, and its style. Sync puts the IDs in the YAML it sends. The file in
// the repo is never changed.
type VideoFile struct {
	Source []byte
	// Images holds each distinct image once, however many scenes show it.
	Images []VideoImage
	// Style is the style the video names, as written, and "" when it names none.
	Style string
	// StyleRef is what the workspace calls Style. Empty leaves it as written.
	StyleRef string
	Problems []string
	Warnings []string
	// RepoPath is where the file is in its repository.
	RepoPath string
	// Design is the video's second file, when it has one.
	Design *VideoFile

	uses  []videoImageUse
	style span
}

type VideoImage struct {
	Path    string // where the file was found
	Hash    string // sha256, hex
	Content []byte
}

// span is a part of Source, from start up to end.
type span struct{ start, end int }

// videoImageUse is where Source names an image.
type videoImageUse struct {
	span
	hash string
	ref  string // as written
}

// Resolved returns the YAML with every local image named by its asset ID, given by content hash,
// and the style by its reference. Only those values change: comments, anchors and line numbers
// stay as they were written. It also returns what each of those values became, so what is stored
// can be turned back into what was written.
func (v *VideoFile) Resolved(assetIDs map[string]string) ([]byte, map[string]string, error) {
	type change struct {
		span
		value string
	}
	var changes []change
	refs := map[string]string{}
	for _, u := range v.uses {
		id := assetIDs[u.hash]
		if id == "" {
			return nil, nil, fmt.Errorf("no asset ID for the image on line %d", 1+bytes.Count(v.Source[:u.start], []byte("\n")))
		}
		changes = append(changes, change{u.span, "asset:" + id})
		refs[u.ref] = "asset:" + id
	}
	if v.StyleRef != "" && v.StyleRef != v.Style {
		changes = append(changes, change{v.style, v.StyleRef})
		refs[v.Style] = v.StyleRef
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].start < changes[j].start })

	var out bytes.Buffer
	at := 0
	for _, c := range changes {
		out.Write(v.Source[at:c.start])
		fmt.Fprintf(&out, "%q", c.value)
		at = c.end
	}
	out.Write(v.Source[at:])
	return out.Bytes(), refs, nil
}

// imageKeys are the fields of a video that name an image, at any depth: a scene's image, the
// screens of a demo, a brand's logo, a background.
var imageKeys = map[string]bool{"image": true, "logo": true}

// rowKeys hold example database rows, whose columns can be called anything, image included.
var rowKeys = map[string]bool{"row": true, "values": true}

// scanVideo finds the local images and the style a video names. Image paths are relative to the video's own file, as
// when it is rendered locally, then to root, the folder of .uigraph.yaml, as other paths there are.
func scanVideo(videoPath, root string, source []byte) *VideoFile {
	v := &VideoFile{Source: source}
	var doc yaml.Node
	if yaml.Unmarshal(source, &doc) != nil {
		return v
	}
	s := videoImageScan{
		v:        v,
		video:    videoPath,
		dirs:     []string{filepath.Dir(videoPath), root},
		boundary: repoBoundary(root),
		lines:    yamlLineStarts(source),
		seen:     map[*yaml.Node]bool{},
		images:   map[string]bool{},
	}
	s.walk(&doc)
	s.thumbnail(&doc)
	s.style(&doc)
	return v
}

type videoImageScan struct {
	v        *VideoFile
	video    string
	dirs     []string
	boundary string
	lines    []int
	seen     map[*yaml.Node]bool
	images   map[string]bool
}

func (s *videoImageScan) walk(n *yaml.Node) {
	if n.Kind != yaml.MappingNode {
		for _, c := range n.Content {
			s.walk(c)
		}
		return
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, value := n.Content[i].Value, n.Content[i+1]
		if rowKeys[key] {
			continue
		}
		if imageKeys[key] {
			// image: *shot names what the anchor holds, so that is what changes.
			target := value
			if target.Kind == yaml.AliasNode {
				target = target.Alias
			}
			if target.Kind == yaml.ScalarNode {
				s.image(target)
				continue
			}
		}
		s.walk(value)
	}
}

func (s *videoImageScan) image(n *yaml.Node) {
	if s.seen[n] {
		return
	}
	s.seen[n] = true

	where := fmt.Sprintf("%s:%d", s.video, n.Line)
	problem := func(format string, args ...any) {
		s.v.Problems = append(s.v.Problems, where+": "+fmt.Sprintf(format, args...))
	}

	ref := strings.TrimSpace(n.Value)
	switch kindOfImageRef(ref) {
	case refElsewhere:
		if strings.HasPrefix(strings.ToLower(ref), "data:") && len(ref) > embeddedImageWarnBytes {
			s.v.Warnings = append(s.v.Warnings, fmt.Sprintf(
				"%s: an image is written into the YAML (%d KB); keep it as a file and give its path instead, like image: ./screens/quote.png",
				where, len(ref)>>10))
		}
		return
	case refAbsolute:
		s.v.Warnings = append(s.v.Warnings, fmt.Sprintf(
			"%s: image %q is not uploaded: use a path relative to the video", where, ref))
		return
	}

	path, content, err := s.read(ref)
	if err != nil {
		problem("image %q %v", ref, err)
		return
	}
	at, ok := scalarSpan(s.v.Source, s.lines, n)
	if !ok {
		problem("write the image path %q on one line", ref)
		return
	}
	sum := sha256.Sum256(content)
	hash := hex.EncodeToString(sum[:])
	s.v.uses = append(s.v.uses, videoImageUse{at, hash, ref})
	if !s.images[hash] {
		s.images[hash] = true
		s.v.Images = append(s.v.Images, VideoImage{Path: path, Hash: hash, Content: content})
	}
}

// aTime is how thumbnail: names a frame of the video, in seconds.
var aTime = regexp.MustCompile(`^\d+(\.\d+)?s?$`)

// thumbnail finds the picture a video picks as its thumbnail. A time or a scene isn't one.
func (s *videoImageScan) thumbnail(doc *yaml.Node) {
	if len(doc.Content) == 0 {
		return
	}
	n := field(doc.Content[0], "thumbnail")
	if n != nil && n.Kind == yaml.ScalarNode && !aTime.MatchString(strings.TrimSpace(n.Value)) {
		s.image(n)
	}
}

// style reads the video's video: { style: … }. A style: anywhere else holds settings, not a name.
func (s *videoImageScan) style(doc *yaml.Node) {
	if len(doc.Content) == 0 {
		return
	}
	n := field(field(doc.Content[0], "video"), "style")
	if n == nil || n.Kind != yaml.ScalarNode || n.Tag == "!!null" || strings.TrimSpace(n.Value) == "" {
		return
	}
	at, ok := scalarSpan(s.v.Source, s.lines, n)
	if !ok {
		s.v.Problems = append(s.v.Problems, fmt.Sprintf("%s:%d: write the style's name on one line", s.video, n.Line))
		return
	}
	s.v.Style, s.v.style = strings.TrimSpace(n.Value), at
}

// field is the value of a mapping's key, through an alias, or nil.
func field(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			if v := n.Content[i+1]; v.Kind != yaml.AliasNode {
				return v
			}
			return n.Content[i+1].Alias
		}
	}
	return nil
}

type imageRefKind int

const (
	refElsewhere imageRefKind = iota // a link, asset:, sample:, data: or a template's {{param}}
	refLocal
	refAbsolute // a path on this machine or on the app's own host
)

var urlScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]+:`)
var windowsDrive = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

func kindOfImageRef(ref string) imageRefKind {
	switch {
	case ref == "", strings.Contains(ref, "{{"), strings.HasPrefix(ref, "$"), strings.HasPrefix(ref, "//"):
		return refElsewhere
	case strings.HasPrefix(ref, "/"), windowsDrive.MatchString(ref), strings.HasPrefix(strings.ToLower(ref), "file:"):
		return refAbsolute
	case urlScheme.MatchString(ref):
		return refElsewhere
	case strings.ContainsAny(ref, `/\`), filepath.Ext(ref) != "":
		return refLocal
	}
	// One bare word: a name some template gives a meaning to, not a file.
	return refElsewhere
}

// read returns the image a path names. Its errors complete the sentence `image "x" …`.
func (s *videoImageScan) read(ref string) (string, []byte, error) {
	var path string
	var info os.FileInfo
	for _, dir := range s.dirs {
		p := filepath.Join(dir, filepath.FromSlash(ref))
		i, err := os.Stat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", nil, fmt.Errorf("can't be read: %v", err)
		}
		path, info = p, i
		break
	}
	if path == "" {
		return "", nil, fmt.Errorf("was not found in %s or %s (a link needs https://)", s.dirs[0], s.dirs[1])
	}
	// Followed through symlinks, so a video can't publish a file from outside the repo.
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, fmt.Errorf("can't be read: %v", err)
	}
	if !within(s.boundary, real) {
		return "", nil, fmt.Errorf("is outside the repository (%s)", s.boundary)
	}
	if !info.Mode().IsRegular() {
		return "", nil, errors.New("is not a file")
	}
	if !validScreenshotExt[strings.ToLower(filepath.Ext(path))] {
		return "", nil, errors.New("must be a .png, .jpg, .jpeg, .gif, .webp or .svg file")
	}
	if info.Size() > maxVideoImageBytes {
		return "", nil, fmt.Errorf("is %.1f MB; the limit is %d MB", float64(info.Size())/(1<<20), maxVideoImageBytes>>20)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return "", nil, fmt.Errorf("can't be read: %v", err)
	}
	switch {
	case len(content) == 0:
		return "", nil, errors.New("is empty")
	case bytes.HasPrefix(content, []byte("version https://git-lfs.github.com/spec/")):
		return "", nil, errors.New("is a Git LFS pointer, not the image: run git lfs pull first")
	case !isImage(path, content):
		return "", nil, errors.New("is not an image, whatever its name says")
	}
	return path, content, nil
}

func isImage(path string, content []byte) bool {
	if strings.EqualFold(filepath.Ext(path), ".svg") {
		return bytes.Contains(content, []byte("<svg"))
	}
	switch http.DetectContentType(content) {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

// repoBoundary is the Git repository root is in, or root itself outside of one. Services of a
// monorepo can share images through it.
func repoBoundary(root string) string {
	abs, err := filepath.Abs(root)
	if err != nil {
		return root
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	for dir := abs; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		if dir == filepath.Dir(dir) {
			return abs
		}
	}
}

func within(dir, path string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(dir, abs)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// yamlLineStarts gives the offset each line starts at, counting line breaks as the YAML parser
// does. It also breaks on NEL, LS and PS, which pasted narration can contain.
func yamlLineStarts(src []byte) []int {
	starts := []int{0}
	for i := 0; i < len(src); {
		r, size := utf8.DecodeRune(src[i:])
		i += size
		switch r {
		case '\r':
			if i < len(src) && src[i] == '\n' {
				i++
			}
			starts = append(starts, i)
		case '\n', '\u0085', '\u2028', '\u2029':
			starts = append(starts, i)
		}
	}
	return starts
}

var nodeProperty = regexp.MustCompile(`^[&!][^\s]*[ \t]+`)

// scalarSpan finds where a scalar is written, after any anchor or tag and with its quotes. It is
// false for a value spread over lines, which has no single place to replace.
func scalarSpan(src []byte, lines []int, n *yaml.Node) (at span, ok bool) {
	if n.Line < 1 || n.Line > len(lines) {
		return span{}, false
	}
	start := lines[n.Line-1]
	if n.Line == 1 {
		start += len(src) - len(bytes.TrimPrefix(src, []byte("\ufeff")))
	}
	for col := 1; col < n.Column; col++ {
		if start >= len(src) {
			return span{}, false
		}
		_, size := utf8.DecodeRune(src[start:])
		start += size
	}
	for {
		p := nodeProperty.Find(src[start:])
		if p == nil {
			break
		}
		start += len(p)
	}

	rest := src[start:]
	switch n.Style &^ yaml.TaggedStyle {
	case 0:
		if !bytes.HasPrefix(rest, []byte(n.Value)) {
			return span{}, false
		}
		return span{start, start + len(n.Value)}, true
	case yaml.SingleQuotedStyle, yaml.DoubleQuotedStyle:
		size := quotedLen(rest)
		if size == 0 || bytes.ContainsAny(rest[:size], "\r\n") {
			return span{}, false
		}
		return span{start, start + size}, true
	}
	return span{}, false
}

// quotedLen is the length of the quoted scalar b starts with, quotes included, or 0.
func quotedLen(b []byte) int {
	if len(b) == 0 || (b[0] != '\'' && b[0] != '"') {
		return 0
	}
	q := b[0]
	for i := 1; i < len(b); i++ {
		switch {
		case q == '"' && b[i] == '\\':
			i++
		case q == '\'' && b[i] == q && i+1 < len(b) && b[i+1] == q:
			i++
		case b[i] == q:
			return i + 1
		}
	}
	return 0
}
