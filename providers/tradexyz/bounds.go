// Package tradexyz reads public market data from Trade.xyz.
package tradexyz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

const BoundsURL = "https://app.trade.xyz/api/bounds"

type AssetBounds struct {
	ExternalFairPrice json.Number `json:"external_fair_px"`
	ReferencePrice    json.Number `json:"reference_px"`
	UpdatedAt         time.Time   `json:"updated_at"`
}

type Client struct {
	endpoint string
	http     *http.Client
}

func NewClient(endpoint string, client *http.Client) *Client {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &Client{endpoint: endpoint, http: client}
}

// Bounds gets all observations in one request. Keys are unqualified asset symbols.
func (c *Client) Bounds(ctx context.Context) (map[string]AssetBounds, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("trade.xyz bounds: HTTP %d", resp.StatusCode)
	}
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > limit {
		return nil, errors.New("trade.xyz bounds response exceeds 1 MiB")
	}
	var snapshot struct {
		Assets map[string]AssetBounds `json:"assets"`
	}
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return nil, fmt.Errorf("decode trade.xyz bounds: %w", err)
	}
	if len(snapshot.Assets) == 0 {
		return nil, errors.New("trade.xyz bounds response has no assets")
	}
	return snapshot.Assets, nil
}
