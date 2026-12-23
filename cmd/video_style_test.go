package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uigraph-oss/uigraph-cli/pkg/config"
	"github.com/uigraph-oss/uigraph-cli/pkg/gateway"
)

const styleUUID = "1b4e28ba-2fa1-11d2-883f-0016d3cca427"

func docsWithStyles(styles ...string) []config.DocRef {
	docs := []config.DocRef{{Name: "Notes", Path: "notes.md"}}
	for _, s := range styles {
		docs = append(docs, config.DocRef{Name: s, Path: "tour.yaml", Video: &config.VideoFile{Style: s}})
	}
	return docs
}

func styleServer(t *testing.T, status int, body string) (*gateway.Client, *[]string) {
	t.Helper()
	asked := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gateway.VideoStyleResolveRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		*asked = append(*asked, req.Style)
		if r.URL.Path != "/v1/sync/video/style/resolve" || r.Header.Get("X-API-Token") != "tok" {
			status = http.StatusInternalServerError
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return gateway.NewClient(srv.URL, "tok"), asked
}

func TestVideoStylesAreLookedUpOncePerName(t *testing.T) {
	client, asked := styleServer(t, 200, `{"ref":"`+styleUUID+`"}`)
	docs := docsWithStyles("fernway", "", "fernway", styleUUID, styleUUID+":light")
	if err := resolveVideoStyles(context.Background(), client, docs); err != nil {
		t.Fatal(err)
	}
	if len(*asked) != 1 || (*asked)[0] != "fernway" {
		t.Errorf("asked for %q, want fernway once", *asked)
	}
	for i, want := range []string{styleUUID, "", styleUUID, "", ""} {
		if got := docs[i+1].Video.StyleRef; got != want {
			t.Errorf("video %d: ref %q, want %q", i, got, want)
		}
	}
}

func TestVideoStyleLookupFailures(t *testing.T) {
	for name, c := range map[string]struct {
		status     int
		body, want string
	}{
		"unknown style": {400, `{"message":"there is no video style \"fernwy\""}`, `there is no video style "fernwy"`},
		"scope":         {403, `{}`, "docs:read"},
		"bad token":     {401, `{}`, "authentication failed"},
		"empty":         {200, `{}`, "missing ref"},
	} {
		t.Run(name, func(t *testing.T) {
			client, _ := styleServer(t, c.status, c.body)
			err := resolveVideoStyles(context.Background(), client, docsWithStyles("fernwy"))
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "tour.yaml") {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}

// Videos in a built-in style synced before the lookup existed, and must keep syncing.
func TestOlderGatewayKeepsTheStyleAsWritten(t *testing.T) {
	client, _ := styleServer(t, 404, "404 Not Found")
	docs := docsWithStyles("graphite")
	if err := resolveVideoStyles(context.Background(), client, docs); err != nil {
		t.Fatal(err)
	}
	v := docs[1].Video
	if v.StyleRef != "" || len(v.Warnings) != 1 || !strings.Contains(v.Warnings[0], "graphite") {
		t.Fatalf("ref %q, warnings %v", v.StyleRef, v.Warnings)
	}
}
