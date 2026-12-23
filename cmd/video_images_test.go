package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uigraph-oss/uigraph-cli/pkg/config"
	"github.com/uigraph-oss/uigraph-cli/pkg/gateway"
)

const testPNG = "\x89PNG\r\n\x1a\nquote"

func videoWithImage(t *testing.T) (*config.VideoFile, string) {
	t.Helper()
	root := t.TempDir()
	video := "x-shot: &shot ./quote.png\nscenes:\n  - image: *shot\n  - image: *shot\n"
	for name, body := range map[string]string{
		"tour.yaml": video, "quote.png": testPNG,
		".uigraph.yaml": "version: 1\nservice:\n  name: Svc\nvideos:\n  - tour.yaml\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load(filepath.Join(root, ".uigraph.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Docs[0].Video, filepath.Join(root, "tour.yaml")
}

func TestVideoImagesAreUploadedAndNamedByAsset(t *testing.T) {
	uploads := map[string]string{}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			body, _ := io.ReadAll(r.Body)
			uploads[r.URL.Path] = r.Header.Get("Content-Type") + " " + string(body)
			return
		}
		var req gateway.AssetPrepareRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if r.URL.Path != "/v1/sync/asset/prepare" || r.Header.Get("X-API-Token") != "tok" {
			http.Error(w, "unexpected", http.StatusInternalServerError)
			return
		}
		id := "file_" + req.ContentHash[:8]
		_ = json.NewEncoder(w).Encode(gateway.AssetPrepareResponse{AssetID: id, UploadURL: srv.URL + "/" + id})
	}))
	defer srv.Close()

	video, path := videoWithImage(t)
	client := gateway.NewClient(srv.URL, "tok")
	up, err := prepareVideo(context.Background(), client, video, nil)
	if err != nil {
		t.Fatal(err)
	}
	content, images := up.content, up.images
	if len(uploads) != 0 {
		t.Fatal("uploaded before the video was known to have changed")
	}
	id := "file_" + video.Images[0].Hash[:8]
	want := "x-shot: &shot \"asset:" + id + "\"\nscenes:\n  - image: *shot\n  - image: *shot\n"
	if string(content) != want {
		t.Errorf("stored\n%s\nwant\n%s", content, want)
	}

	// The same files give the same YAML, which is how an unchanged video is skipped.
	again, err := prepareVideo(context.Background(), client, video, nil)
	if err != nil || string(again.content) != string(content) || again.repo.Hash != up.repo.Hash {
		t.Errorf("second sync differs: %v\n%s", err, again.content)
	}

	if err := uploadVideoImages(context.Background(), images); err != nil {
		t.Fatal(err)
	}
	if len(uploads) != 1 || uploads["/"+id] != "image/png "+testPNG {
		t.Errorf("uploads: %q", uploads)
	}
	if onDisk, _ := os.ReadFile(path); !strings.Contains(string(onDisk), "./quote.png") {
		t.Error("the repo's file was changed")
	}
}

func TestPrepareVideoImagesFailures(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"older gateway":  {404, `404 Not Found`, gateway.ErrAssetsUnsupported.Error()},
		"bad token":      {401, `{}`, "authentication failed"},
		"empty response": {200, `{}`, "missing assetId or uploadUrl"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(c.status)
				_, _ = io.WriteString(w, c.body)
			}))
			defer srv.Close()
			video, _ := videoWithImage(t)
			_, err := prepareVideo(context.Background(), gateway.NewClient(srv.URL, "tok"), video, nil)
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "quote.png") {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			if c.status == 404 && !errors.Is(err, gateway.ErrAssetsUnsupported) {
				t.Error("not ErrAssetsUnsupported")
			}
		})
	}
}

// A video with no local images must sync with a gateway that has no asset endpoint.
func TestVideoWithoutLocalImagesNeedsNoGateway(t *testing.T) {
	video := &config.VideoFile{Source: []byte("image: https://example.com/a.png\n")}
	up, err := prepareVideo(context.Background(), gateway.NewClient("http://127.0.0.1:0", "tok"), video, nil)
	if err != nil || len(up.images) != 0 || string(up.content) != string(video.Source) {
		t.Fatalf("%+v, %v", up, err)
	}
}

func TestFailedVideoImageUploadIsReported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	err := uploadVideoImages(context.Background(), []pendingImage{{VideoImage: config.VideoImage{Path: "a.png"}, uploadURL: srv.URL}})
	if err == nil || !strings.Contains(err.Error(), "a.png") {
		t.Fatalf("err = %v", err)
	}
}

func TestTwoFileVideo(t *testing.T) {
	root := t.TempDir()
	story := "title: Tour\nthumbnail: ./cover.png\nvideo: { style: Acme }\nscenes:\n  - { id: a, template: canvas }\n"
	drawn := "scenes:\n  a: { nodes: [{ image: ../quote.png }] } # drawn\n"
	if err := os.MkdirAll(filepath.Join(root, "tour"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"tour/video.yaml": story, "tour/design.yaml": drawn, "tour/cover.png": testPNG, "quote.png": testPNG + "2", "one.yaml": "title: One\n",
		".uigraph.yaml": "version: 1\nservice:\n  name: Svc\nvideos:\n  - path: tour/video.yaml\n    designPath: tour/design.yaml\n  - one.yaml\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load(filepath.Join(root, ".uigraph.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gateway.AssetPrepareRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(gateway.AssetPrepareResponse{AssetID: "file_" + req.ContentHash[:4], UploadURL: srv.URL + "/x"})
	}))
	defer srv.Close()

	video := cfg.Docs[0].Video
	video.StyleRef = "style-1"
	up, err := prepareVideo(context.Background(), gateway.NewClient(srv.URL, "tok"), video, videoPaths(cfg.Docs))
	if err != nil {
		t.Fatal(err)
	}
	if up.repo.Path != "tour/video.yaml" || up.repo.DesignPath != "tour/design.yaml" || strings.Join(up.repo.Paths, " ") != "tour/video.yaml one.yaml" {
		t.Fatalf("repo %+v", up.repo)
	}
	cover, quote := "asset:file_"+video.Images[0].Hash[:4], "asset:file_"+video.Design.Images[0].Hash[:4]
	var got gateway.VideoBundle
	if err := json.Unmarshal(up.bundle, &got); err != nil {
		t.Fatal(err)
	}
	if got.Sources.Video != story || *got.Sources.Design != drawn {
		t.Errorf("sources %+v", got.Sources)
	}
	if want := strings.NewReplacer("./cover.png", `"`+cover+`"`, "Acme", `"style-1"`).Replace(story); got.Files.Video != want {
		t.Errorf("stored\n%s\nwant\n%s", got.Files.Video, want)
	}
	if want := strings.Replace(drawn, "../quote.png", `"`+quote+`"`, 1); *got.Files.Design != want {
		t.Errorf("stored\n%s\nwant\n%s", *got.Files.Design, want)
	}
	if got.Refs.Video["./cover.png"] != cover || got.Refs.Video["Acme"] != "style-1" || got.Refs.Design["../quote.png"] != quote {
		t.Errorf("refs %+v", got.Refs)
	}
	if len(up.images) != 2 {
		t.Errorf("%d images to upload, want 2", len(up.images))
	}

	if body, err := up.body(&gateway.ServiceDocPrepareResponse{VideoBundle: true}); err != nil || string(body) != string(up.bundle) {
		t.Errorf("bundle: %v", err)
	}
	if _, err := up.body(&gateway.ServiceDocPrepareResponse{}); !errors.Is(err, errTwoFileVideos) {
		t.Errorf("an older gateway: %v", err)
	}
	one, err := prepareVideo(context.Background(), nil, cfg.Docs[1].Video, nil)
	if err != nil {
		t.Fatal(err)
	}
	if body, err := one.body(&gateway.ServiceDocPrepareResponse{}); err != nil || string(body) != "title: One\n" {
		t.Errorf("an older gateway gets %q, %v", body, err)
	}
}
