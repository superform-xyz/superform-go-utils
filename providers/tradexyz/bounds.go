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
	return &Client{endpoint: endpoint, http: httpClient(client)}
}

func httpClient(client *http.Client) *http.Client {
	if client != nil {
		return client
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// Bounds gets all observations in one request. Keys are unqualified asset symbols.
func (c *Client) Bounds(ctx context.Context) (map[string]AssetBounds, error) {
	raw, err := get(ctx, c.http, c.endpoint)
	if err != nil {
		return nil, fmt.Errorf("trade.xyz bounds: %w", err)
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

func get(ctx context.Context, client *http.Client, endpoint string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > limit {
		return nil, errors.New("trade.xyz response exceeds 1 MiB")
	}
	return raw, nil
}
