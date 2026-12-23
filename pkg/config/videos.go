package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// WalkthroughFileType is the doc file type a video's YAML is stored under. A repo does not
// write it: videos have their own top-level section. ("video" is an uploaded video file.)
const WalkthroughFileType = "walkthrough"

// VideoRef is an entry of the videos section: the path of a video's YAML, or that path with a
// name and the file that says how its scenes are drawn, as a diagram has its contextPath.
type VideoRef struct {
	Name       string `yaml:"name,omitempty"`
	Path       string `yaml:"path"`
	DesignPath string `yaml:"designPath,omitempty"`
}

func (v *VideoRef) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		v.Path = n.Value
		return nil
	}
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: write a video as its path, or with a path and a designPath", n.Line)
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		var to *string
		switch key := n.Content[i]; key.Value {
		case "name":
			to = &v.Name
		case "path":
			to = &v.Path
		case "designPath":
			to = &v.DesignPath
		default:
			return fmt.Errorf("line %d: a video has no %q: it takes name, path and designPath", key.Line, key.Value)
		}
		if err := n.Content[i+1].Decode(to); err != nil {
			return err
		}
	}
	return nil
}

func (v VideoRef) MarshalYAML() (any, error) {
	if v.Name == "" && v.DesignPath == "" {
		return v.Path, nil
	}
	type plain VideoRef
	return plain(v), nil
}

// videoDocs turns the videos section into docs so videos sync through the same path as other
// files. Paths are relative to the config file, like the paths of diagrams and docs. A video is
// named by its entry, its title, or its file name, whichever comes first.
func videoDocs(root string, entries []VideoRef) ([]DocRef, error) {
	var docs []DocRef
	for i, entry := range entries {
		if strings.TrimSpace(entry.Path) == "" {
			return nil, fmt.Errorf("videos[%d] is empty: write the path of a video's YAML", i)
		}
		abs := func(path string) string {
			if path == "" || filepath.IsAbs(path) {
				return path
			}
			return filepath.Join(root, path)
		}
		path, designPath := abs(entry.Path), abs(entry.DesignPath)
		var head struct {
			Title       string `yaml:"title"`
			Description string `yaml:"description"`
		}
		if err := readYAML(path, fmt.Sprintf("videos[%d] file", i), &head); err != nil {
			return nil, err
		}
		if designPath != "" {
			var design yaml.Node
			if err := readYAML(designPath, fmt.Sprintf("videos[%d] design file", i), &design); err != nil {
				return nil, err
			}
		}
		name := entry.Name
		if name == "" {
			name = head.Title
		}
		if name == "" {
			base := filepath.Base(path)
			name = strings.TrimSuffix(strings.TrimSuffix(base, filepath.Ext(base)), ".video")
		}
		docs = append(docs, DocRef{
			Name: name, Path: path, DesignPath: designPath, FileType: WalkthroughFileType, Description: head.Description,
		})
	}
	return docs, nil
}

// loadVideos reads the files of every video among docs. One that can't be read is reported by
// Validate.
func loadVideos(root string, docs []DocRef) error {
	for i := range docs {
		d := &docs[i]
		if d.FileType != WalkthroughFileType {
			continue
		}
		source, err := os.ReadFile(d.Path)
		if err != nil {
			continue
		}
		d.Video = scanVideo(d.Path, root, source)
		d.Video.RepoPath = repoPath(root, d.Path)
		if d.DesignPath == "" {
			continue
		}
		if source, err = os.ReadFile(d.DesignPath); err != nil {
			return fmt.Errorf("read video design file: %w", err)
		}
		d.Video.Design = scanVideo(d.DesignPath, root, source)
		d.Video.Design.RepoPath = repoPath(root, d.DesignPath)
	}
	return nil
}

// repoPath is a file's path in its Git repository, or in root outside of one, with slashes.
func repoPath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return ""
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	if rel, err = filepath.Rel(repoBoundary(root), filepath.Join(abs, rel)); err != nil {
		return ""
	}
	return filepath.ToSlash(rel)
}
