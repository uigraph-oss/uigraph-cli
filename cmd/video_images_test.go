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
	content, images, err := prepareVideoImages(context.Background(), client, video)
	if err != nil {
		t.Fatal(err)
	}
	if len(uploads) != 0 {
		t.Fatal("uploaded before the video was known to have changed")
	}
	id := "file_" + video.Images[0].Hash[:8]
	want := "x-shot: &shot \"asset:" + id + "\"\nscenes:\n  - image: *shot\n  - image: *shot\n"
	if string(content) != want {
		t.Errorf("stored\n%s\nwant\n%s", content, want)
	}

	// The same files give the same YAML, which is how an unchanged video is skipped.
	again, _, err := prepareVideoImages(context.Background(), client, video)
	if err != nil || string(again) != string(content) {
		t.Errorf("second sync differs: %v\n%s", err, again)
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
			_, _, err := prepareVideoImages(context.Background(), gateway.NewClient(srv.URL, "tok"), video)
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
	content, images, err := prepareVideoImages(context.Background(), gateway.NewClient("http://127.0.0.1:0", "tok"), video)
	if err != nil || len(images) != 0 || string(content) != string(video.Source) {
		t.Fatalf("%q, %d images, %v", content, len(images), err)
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
