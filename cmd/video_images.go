package cmd

import (
	"context"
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

// prepareVideoImages returns the YAML to store for a video, with its images and style named by
// ID, and the local images, still to be uploaded.
func prepareVideoImages(ctx context.Context, client *gateway.Client, video *config.VideoFile) ([]byte, []pendingImage, error) {
	ids := make(map[string]string, len(video.Images))
	pending := make([]pendingImage, 0, len(video.Images))
	for _, img := range video.Images {
		resp, err := client.PrepareAssetUpload(ctx, gateway.AssetPrepareRequest{ContentHash: img.Hash})
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", img.Path, err)
		}
		ids[img.Hash] = resp.AssetID
		pending = append(pending, pendingImage{VideoImage: img, uploadURL: resp.UploadURL})
	}
	content, err := video.Resolved(ids)
	if err != nil {
		return nil, nil, err
	}
	return content, pending, nil
}

func uploadVideoImages(ctx context.Context, images []pendingImage) error {
	for _, img := range images {
		if err := uploadToS3(ctx, img.uploadURL, img.Content, "image", img.Path); err != nil {
			return fmt.Errorf("%s: %w", img.Path, err)
		}
	}
	return nil
}
