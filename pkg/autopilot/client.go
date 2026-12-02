// Package autopilot calls UIGraph Autopilot's public API as the engineer, with
// their own user token (not the CI service-account token sync uses): what is
// allowed depends on who they are.
package autopilot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Client struct {
	BaseURL string // e.g. https://app.example.com (Autopilot routes live under /api/v1/autopilot)
	Token   string
	HTTP    *http.Client
}

// Readiness is what Autopilot stored.
type Readiness struct {
	ServiceID   string    `json:"serviceId"`
	ServiceName string    `json:"serviceName"`
	Status      string    `json:"status"`
	Commit      string    `json:"commit"`
	CheckedAt   time.Time `json:"checkedAt"`
}

// ReportReadiness stores a check result for service (its name or id). Only
// the service's owning team and org admins may.
func (c *Client) ReportReadiness(ctx context.Context, orgID, service string, report any) (*Readiness, error) {
	body, err := json.Marshal(report)
	if err != nil {
		return nil, err
	}
	u := strings.TrimRight(c.BaseURL, "/") + "/api/v1/autopilot/orgs/" + url.PathEscape(orgID) +
		"/services/" + url.PathEscape(service) + "/readiness"
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.Token)
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return nil, fmt.Errorf("autopilot refused the token (401): check UIGRAPH_USER_TOKEN and the org id")
	case http.StatusForbidden:
		return nil, fmt.Errorf("only the service's owning team or an org admin can report its readiness (403)")
	case http.StatusNotFound:
		return nil, fmt.Errorf("service %q not found in the catalog (404); sync it first", service)
	default:
		return nil, fmt.Errorf("autopilot answered %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var out Readiness
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("autopilot response: %w", err)
	}
	return &out, nil
}
