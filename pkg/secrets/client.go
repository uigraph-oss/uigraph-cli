// Package secrets calls UIGraph Autopilot's secret store as the engineer,
// with their own user token. Values are write-only: the store never returns
// one, and nothing here can ask for one.
package secrets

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
	BaseURL string // the UIGraph URL serving /api/v1/autopilot
	Token   string
	HTTP    *http.Client
}

// View is the store's description of a secret. It never holds a value.
type View struct {
	Service     string     `json:"service"`
	Name        string     `json:"name"`
	Kind        string     `json:"kind"`
	Ref         string     `json:"ref,omitempty"`
	Version     int        `json:"version"`
	SetBy       string     `json:"setBy"`
	RotatedAt   time.Time  `json:"rotatedAt"`
	RotationDue bool       `json:"rotationDue"`
	Approved    bool       `json:"approved"`
	ApprovedBy  string     `json:"approvedBy,omitempty"`
	Revoked     bool       `json:"revoked"`
	LastUsedAt  *time.Time `json:"lastUsedAt,omitempty"`
}

func (c *Client) url(orgID string, parts ...string) string {
	u := strings.TrimRight(c.BaseURL, "/") + "/api/v1/autopilot/orgs/" + url.PathEscape(orgID) + "/secrets"
	for _, p := range parts {
		u += "/" + url.PathEscape(p)
	}
	return u
}

// Set stores value for (service, name). It is sent only in the request body.
func (c *Client) Set(ctx context.Context, orgID, service, name, value string) (*View, error) {
	var v View
	return &v, c.do(ctx, http.MethodPut, c.url(orgID, service, name), map[string]string{"value": value}, &v)
}

// Link stores a reference (vault://…, aws-sm://…) for Autopilot to resolve at use time.
func (c *Client) Link(ctx context.Context, orgID, service, name, ref string) (*View, error) {
	var v View
	return &v, c.do(ctx, http.MethodPut, c.url(orgID, service, name), map[string]string{"ref": ref}, &v)
}

func (c *Client) List(ctx context.Context, orgID, service string) ([]View, error) {
	u := c.url(orgID)
	if service != "" {
		u += "?service=" + url.QueryEscape(service)
	}
	var out struct {
		Items []View `json:"items"`
	}
	return out.Items, c.do(ctx, http.MethodGet, u, nil, &out)
}

func (c *Client) do(ctx context.Context, method, u string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		// The error names the URL, never the body.
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return fmt.Errorf("autopilot refused the token (401): check UIGRAPH_USER_TOKEN and the org id")
	case http.StatusForbidden:
		return fmt.Errorf("not allowed (403): secrets are set by org members with their own token")
	default:
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(b, &e)
		if e.Error == "" {
			e.Error = http.StatusText(resp.StatusCode)
		}
		return fmt.Errorf("autopilot answered %d: %s", resp.StatusCode, e.Error)
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("autopilot response: %w", err)
	}
	return nil
}
