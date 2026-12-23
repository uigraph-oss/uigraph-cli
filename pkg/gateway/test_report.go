package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/uigraph-oss/uigraph-cli/pkg/junit"
)

type AssetPrepareResponse struct {
	AssetID   string `json:"assetId"`
	UploadURL string `json:"uploadUrl"`
}

type TestReportSyncRequest struct {
	ServiceName   string         `json:"serviceName"`
	PackName      string         `json:"packName"`
	ExternalID    string         `json:"externalId"`
	Environment   string         `json:"environment"`
	ReleaseLabel  string         `json:"releaseLabel,omitempty"`
	CommitHash    string         `json:"commitHash,omitempty"`
	Branch        string         `json:"branch,omitempty"`
	CIURL         string         `json:"ciUrl,omitempty"`
	StartedAt     *time.Time     `json:"startedAt,omitempty"`
	DurationMs    int64          `json:"durationMs"`
	PassedCount   int            `json:"passedCount"`
	FailedCount   int            `json:"failedCount"`
	SkippedCount  int            `json:"skippedCount"`
	Results       []junit.Result `json:"results"`
	ReportAssetID string         `json:"reportAssetId,omitempty"`
	ReportType    string         `json:"reportType,omitempty"`
	ReportName    string         `json:"reportName,omitempty"`
}

type TestReportSyncResponse struct {
	Created       bool   `json:"created"`
	ServiceID     string `json:"serviceId"`
	TestRunID     string `json:"testRunId"`
	TestPackID    string `json:"testPackId"`
	OverallStatus string `json:"overallStatus"`
}

// PrepareAsset asks for a place to upload a file that belongs to the org. The same content always
// gets the same id.
func (c *Client) PrepareAsset(ctx context.Context, contentHash string) (*AssetPrepareResponse, error) {
	var out AssetPrepareResponse
	return &out, c.post(ctx, "/v1/sync/asset/prepare", map[string]string{"contentHash": contentHash}, &out)
}

func (c *Client) SyncTestReport(ctx context.Context, req TestReportSyncRequest) (*TestReportSyncResponse, error) {
	var out TestReportSyncResponse
	return &out, c.post(ctx, "/v1/sync/service/test-report", req, &out)
}

func (c *Client) post(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("failed to marshal request: %w", err)
	}
	// A gateway that does not answer must not hold up the CI job.
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Token", c.token)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read response: %w", err)
	}
	if resp.StatusCode >= 400 {
		var said struct {
			Message string `json:"message"`
		}
		switch resp.StatusCode {
		case http.StatusNotFound, http.StatusConflict:
			// These say which service is missing, or which pack is in the way.
			if json.Unmarshal(respBody, &said) == nil && said.Message != "" {
				return errors.New(said.Message)
			}
		case http.StatusRequestEntityTooLarge:
			return errors.New("the gateway, or a proxy in front of it, refused the report as too large")
		}
		return formatGatewayError(resp.StatusCode, respBody)
	}
	if err := json.Unmarshal(respBody, out); err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}
	return nil
}
