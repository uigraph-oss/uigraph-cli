package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/uigraph-oss/uigraph-cli/pkg/config"
	"github.com/uigraph-oss/uigraph-cli/pkg/gateway"
)

type pendingImage struct {
	config.VideoImage
	uploadURL string
}

// styleID is a style already named by ID, as videos saved in the app name it.
var styleID = regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}(:|$)`)

// resolveVideoStyles looks up the Catalog style each video names, once per name. A gateway that
// can't leaves the videos as written, which is right for the built-in styles.
func resolveVideoStyles(ctx context.Context, client *gateway.Client, docs []config.DocRef) error {
	refs := map[string]string{}
	for _, doc := range docs {
		if doc.Video == nil || doc.Video.Style == "" || styleID.MatchString(doc.Video.Style) {
			continue
		}
		name := doc.Video.Style
		if _, known := refs[name]; !known {
			ref, err := client.ResolveVideoStyle(ctx, name)
			if errors.Is(err, gateway.ErrStyleNamesUnsupported) {
				doc.Video.Warnings = append(doc.Video.Warnings, fmt.Sprintf("%v: style %q is sent as written", err, name))
			} else if err != nil {
				return fmt.Errorf("%s: %w", doc.Path, err)
			}
			refs[name] = ref
		}
		doc.Video.StyleRef = refs[name]
	}
	return nil
}

// videoUpload is a video ready to store: its images, still to be uploaded, and its YAML, with its
// images and style named by ID.
type videoUpload struct {
	images  []pendingImage
	content []byte // for a gateway that takes a video as one file
	bundle  []byte
	repo    gateway.RepoVideo
}

func prepareVideo(ctx context.Context, client *gateway.Client, video *config.VideoFile, paths []string) (*videoUpload, error) {
	up := &videoUpload{repo: gateway.RepoVideo{Path: video.RepoPath, Paths: paths}}
	ids := map[string]string{}
	files := []*config.VideoFile{video}
	if video.Design != nil {
		files = append(files, video.Design)
		up.repo.DesignPath = video.Design.RepoPath
	}
	for _, f := range files {
		for _, img := range f.Images {
			if ids[img.Hash] != "" {
				continue
			}
			resp, err := client.PrepareAssetUpload(ctx, gateway.AssetPrepareRequest{ContentHash: img.Hash})
			if err != nil {
				return nil, fmt.Errorf("%s: %w", img.Path, err)
			}
			ids[img.Hash] = resp.AssetID
			up.images = append(up.images, pendingImage{VideoImage: img, uploadURL: resp.UploadURL})
		}
	}

	var bundle gateway.VideoBundle
	content, refs, err := video.Resolved(ids)
	if err != nil {
		return nil, err
	}
	up.content = content
	bundle.Files.Video, bundle.Sources.Video, bundle.Refs.Video = string(content), string(video.Source), refs
	if video.Design != nil {
		content, refs, err := video.Design.Resolved(ids)
		if err != nil {
			return nil, err
		}
		stored, written := string(content), string(video.Design.Source)
		bundle.Files.Design, bundle.Sources.Design, bundle.Refs.Design = &stored, &written, refs
	}
	if up.bundle, err = json.Marshal(bundle); err != nil {
		return nil, err
	}
	up.repo.Hash = sha256Hex(up.bundle)
	return up, nil
}

// errTwoFileVideos is what a gateway that only takes a video as one file leaves to say.
var errTwoFileVideos = errors.New("this gateway can't join a video kept in two files yet: update the gateway, or keep the video in one file")

// body is what to upload to a gateway that answered prepare with resp.
func (up *videoUpload) body(resp *gateway.ServiceDocPrepareResponse) ([]byte, error) {
	if resp.VideoBundle {
		return up.bundle, nil
	}
	if up.repo.DesignPath != "" {
		return nil, errTwoFileVideos
	}
	return up.content, nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// videoPaths are the files in the repository that are videos.
func videoPaths(docs []config.DocRef) []string {
	paths := []string{}
	for _, d := range docs {
		if d.Video != nil {
			paths = append(paths, d.Video.RepoPath)
		}
	}
	return paths
}

func uploadVideoImages(ctx context.Context, images []pendingImage) error {
	for _, img := range images {
		if err := uploadToS3(ctx, img.uploadURL, img.Content, "image", img.Path); err != nil {
			return fmt.Errorf("%s: %w", img.Path, err)
		}
	}
	return nil
}
