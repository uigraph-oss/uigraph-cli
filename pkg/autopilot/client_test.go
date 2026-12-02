package autopilot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReportReadiness(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.EscapedPath() != "/api/v1/autopilot/orgs/o1/services/UIGraph%20API/readiness" ||
			r.Header.Get("Authorization") != "Bearer user-tok" {
			t.Errorf("request: %s %s %q", r.Method, r.URL.EscapedPath(), r.Header.Get("Authorization"))
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"serviceId":"s1","serviceName":"UIGraph API","status":"ready","commit":"abc1234"}`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL + "/", Token: "user-tok"}
	out, err := c.ReportReadiness(context.Background(), "o1", "UIGraph API", map[string]string{"status": "ready"})
	if err != nil || out.ServiceID != "s1" || got["status"] != "ready" {
		t.Fatalf("%+v %v %v", out, err, got)
	}
}

func TestReportReadinessRefusals(t *testing.T) {
	for code, want := range map[int]string{401: "UIGRAPH_USER_TOKEN", 403: "owning team", 404: "sync it first", 500: "500"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }))
		_, err := (&Client{BaseURL: srv.URL, Token: "t"}).ReportReadiness(context.Background(), "o", "s", nil)
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%d: %v", code, err)
		}
	}
}
