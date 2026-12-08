package hyperliquid

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
	"github.com/superform-xyz/superform-go-utils/pkg/http_client"
)

// These captures exercise wire text and open-position fields rather than
// deriving a response from the SDK's own data structures.
func TestInfoReadsPreserveWireValues(t *testing.T) {
	user := common.HexToAddress("0xABCDEF0000000000000000000000000000000123")
	responses := map[string]string{
		"clearinghouseState":          `{"marginSummary":{"accountValue":"332.396495","totalNtlPos":"3323.160170","totalRawUsd":"-2990.763675","totalMarginUsed":"332.316017"},"withdrawable":"0","assetPositions":[{"type":"oneWay","position":{"coin":"ETH","szi":"1.23","unrealizedPnl":"-5.11","entryPx":null}}],"time":1755640000000}`,
		"spotClearinghouseState":      `{"balances":[{"coin":"USDC","token":0,"total":"4.8771","hold":"0.0","entryNtl":"4.8"}]}`,
		"extraAgents":                 `[{"address":"0xa54bae3cc20f1c9dda3a8d1b35f6614023461f02","name":"mobile","validUntil":1863632559923}]`,
		"userNonFundingLedgerUpdates": `[{"time":1755640000000,"hash":"0x1234","delta":{"type":"send","usdcValue":"1.00000001","user":"0xabc","destination":"0xdef","token":"USDC","fee":"0.01"}}]`,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		var request struct {
			Type      string `json:"type"`
			User      string `json:"user"`
			StartTime int64  `json:"startTime"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		require.Equal(t, strings.ToLower(user.Hex()), request.User)
		if request.Type == "userNonFundingLedgerUpdates" {
			require.Equal(t, int64(123), request.StartTime)
		}
		response, ok := responses[request.Type]
		require.True(t, ok)
		_, err := io.WriteString(w, response)
		require.NoError(t, err)
	}))
	defer server.Close()
	c := newInfoClient(server.URL, WithHTTPClient(server.Client()))
	perp, err := c.ClearinghouseState(context.Background(), user)
	require.NoError(t, err)
	require.Equal(t, "-2990.763675", perp.MarginSummary.TotalRawUsd)
	require.Equal(t, "0", perp.Withdrawable)
	require.Len(t, perp.AssetPositions, 1)
	require.Equal(t, "-5.11", perp.AssetPositions[0].Position.UnrealizedPnl)
	require.Nil(t, perp.AssetPositions[0].Position.EntryPx)
	spot, err := c.SpotClearinghouseState(context.Background(), user)
	require.NoError(t, err)
	require.Equal(t, []SpotBalance{{Coin: "USDC", Token: 0, Total: "4.8771", Hold: "0.0", EntryNtl: "4.8"}}, spot.Balances)
	agents, err := c.ExtraAgents(context.Background(), user)
	require.NoError(t, err)
	require.Equal(t, common.HexToAddress("0xa54bae3cc20f1c9dda3a8d1b35f6614023461f02"), agents[0].Address)
	ledger, err := c.NonFundingLedgerUpdates(context.Background(), user, 123)
	require.NoError(t, err)
	require.Equal(t, "send", ledger[0].Delta.Type)
	require.Equal(t, "1.00000001", ledger[0].Delta.UsdcValue)
}

func TestSpotMetadataAndContexts(t *testing.T) {
	for _, tc := range []struct {
		name    string
		body    string
		wantErr bool
	}{
		{"valid", `[{"tokens":[{"name":"HYPE","index":150,"weiDecimals":8,"evmContract":{"address":"0x2222222222222222222222222222222222222222","evm_extra_wei_decimals":10}}],"universe":[{"name":"HYPE/USDC","tokens":[150,0],"isCanonical":true,"index":1}]},[{"midPx":null,"markPx":"24.123456789"}]]`, false},
		{"missing contexts", `[{}]`, true},
		{"invalid meta", `[1,[]]`, true},
		{"invalid contexts", `[{},1]`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request map[string]string
				require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
				require.Equal(t, map[string]string{"type": "spotMetaAndAssetCtxs"}, request)
				_, err := io.WriteString(w, tc.body)
				require.NoError(t, err)
			}))
			defer server.Close()
			meta, contexts, err := newInfoClient(server.URL, WithHTTPClient(server.Client())).SpotMetaAndAssetCtxs(context.Background())
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, int64(150), meta.Tokens[0].Index)
			require.Equal(t, int32(10), meta.Tokens[0].EvmContract.EvmExtraWeiDecimals)
			require.Nil(t, contexts[0].MidPx)
			require.Equal(t, "24.123456789", *contexts[0].MarkPx)
		})
	}
}

func TestInfoFailureMetadataAndNoRetries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		limit  int64
		kind   ErrorKind
	}{
		{"rate limited", 429, `{}`, 1024, ""},
		{"server error", 503, strings.Repeat("e", 600), 1024, ""},
		{"oversized", 200, `{"value":"123456"}`, 8, ErrorDecode},
		{"invalid JSON", 200, `{`, 1024, ErrorDecode},
		{"trailing JSON", 200, `{} {}`, 1024, ErrorDecode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Date", "Thu, 29 Oct 2026 09:00:00 GMT")
				w.WriteHeader(tc.status)
				_, err := io.WriteString(w, tc.body)
				require.NoError(t, err)
			}))
			defer server.Close()
			var out map[string]any
			meta, err := newInfoClient(server.URL, WithHTTPClient(server.Client()), WithResponseLimit(tc.limit)).Post(context.Background(), map[string]string{"type": "test"}, &out)
			require.Error(t, err)
			require.True(t, meta.Dispatched)
			require.Equal(t, tc.status, meta.StatusCode)
			require.Equal(t, "Thu, 29 Oct 2026 09:00:00 GMT", meta.Date)
			require.Equal(t, int64(1), calls.Load())
			if tc.status == 429 {
				require.ErrorIs(t, err, ErrRateLimited)
			} else if tc.status == 503 {
				var httpErr *HTTPError
				require.ErrorAs(t, err, &httpErr)
				require.Empty(t, httpErr.Body)
			} else {
				var requestErr *RequestError
				require.ErrorAs(t, err, &requestErr)
				require.Equal(t, tc.kind, requestErr.Kind)
			}
		})
	}
}

type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

func TestInfoConstructorsShareDefaultsAndOptions(t *testing.T) {
	transport := &http.Client{Timeout: time.Second}
	for _, opts := range [][]InfoOption{nil, {WithHTTPClient(transport), WithResponseLimit(64)}} {
		configured, err := NewDedicatedInfoClient(MainnetInfoURL, opts...)
		require.NoError(t, err)
		require.Equal(t, NewPublicInfoClient(opts...), configured)
	}
}

func TestPublicInfoClientUsesMainnetAndPreservesBoundedDiagnostics(t *testing.T) {
	doer := doerFunc(func(req *http.Request) (*http.Response, error) {
		require.Equal(t, MainnetInfoURL, req.URL.String())
		return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(strings.Repeat("e", 600)))}, nil
	})
	_, err := NewPublicInfoClient(WithHTTPClient(doer)).Post(t.Context(), SpotMetaRequest(), new(SpotMeta))
	var status *HTTPError
	require.ErrorAs(t, err, &status)
	require.Equal(t, strings.Repeat("e", 512), status.Body)
}

func TestPrivateInfoEndpointErrorsAndRedirects(t *testing.T) {
	const secret = "private-path-token"
	var redirected atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected.Add(1) }))
	t.Cleanup(target.Close)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("redirect") {
			http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
			return
		}
		http.Error(w, r.URL.String()+" "+secret, http.StatusBadGateway)
	}))
	t.Cleanup(server.Close)
	httpClient := server.Client()
	for _, tc := range []struct {
		query string
		want  int
	}{{"", 502}, {"?redirect", 307}} {
		endpoint := server.URL + "/" + secret + "/info" + tc.query
		meta, err := newInfoClient(endpoint, WithHTTPClient(httpClient)).Post(t.Context(), SpotMetaRequest(), new(SpotMeta))
		require.True(t, meta.Dispatched)
		require.Equal(t, tc.want, meta.StatusCode)
		var status *HTTPError
		require.ErrorAs(t, err, &status)
		require.Empty(t, status.Body)
		require.NotContains(t, err.Error(), secret)
	}
	require.Zero(t, redirected.Load())
	require.Nil(t, httpClient.CheckRedirect, "the caller's client is also used for other services")

	for _, cause := range []error{errors.New(secret), fmt.Errorf("%s: %w", secret, context.DeadlineExceeded)} {
		client := newInfoClient(server.URL+"/"+secret, WithHTTPClient(doerFunc(func(*http.Request) (*http.Response, error) { return nil, cause })))
		_, err := client.Post(t.Context(), SpotMetaRequest(), new(SpotMeta))
		var requestErr *RequestError
		require.ErrorAs(t, err, &requestErr)
		require.Equal(t, ErrorTransport, requestErr.Kind)
		require.NotContains(t, err.Error(), secret)
		require.Equal(t, errors.Is(cause, context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded))
	}
	meta, err := newInfoClient("https://"+secret+"/%zz").Post(t.Context(), SpotMetaRequest(), new(SpotMeta))
	require.Error(t, err)
	require.False(t, meta.Dispatched)
	require.NotContains(t, err.Error(), secret)
}

func TestPrivateInfoStatusFromSharedHTTPTransport(t *testing.T) {
	const secret = "private-gateway-token"
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusTooManyRequests} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, r.URL.Path, status)
		}))
		t.Cleanup(server.Close)
		client := http_client.NewClientBuilder().SetRetry(0, time.Second).BuildClient()
		meta, err := newInfoClient(server.URL+"/"+secret, WithHTTPClient(client)).Post(t.Context(), SpotMetaRequest(), new(SpotMeta))
		require.True(t, meta.Dispatched)
		require.Equal(t, status, meta.StatusCode)
		require.ErrorContains(t, err, fmt.Sprintf("status %d", status))
		require.NotContains(t, err.Error(), secret)
		require.Equal(t, status == http.StatusTooManyRequests, errors.Is(err, ErrRateLimited))
	}
}

func TestInfoDispatchBoundaryAndCancellation(t *testing.T) {
	var calls int
	c := newInfoClient("http://example.invalid", WithHTTPClient(doerFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		return nil, r.Context().Err()
	})))
	var out any
	meta, err := c.Post(context.Background(), make(chan int), &out)
	require.Error(t, err)
	require.False(t, meta.Dispatched)
	var requestErr *RequestError
	require.ErrorAs(t, err, &requestErr)
	require.Equal(t, ErrorEncode, requestErr.Kind)
	meta, err = newInfoClient("://invalid", WithHTTPClient(c.httpClient)).Post(context.Background(), struct{}{}, &out)
	require.Error(t, err)
	require.False(t, meta.Dispatched)
	require.ErrorAs(t, err, &requestErr)
	require.Equal(t, ErrorRequest, requestErr.Kind)
	require.Zero(t, calls)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	meta, err = c.Post(ctx, struct{}{}, &out)
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, meta.Dispatched)
	require.Equal(t, 1, calls)
	require.ErrorAs(t, err, &requestErr)
	require.Equal(t, ErrorTransport, requestErr.Kind)
}

func TestNormalizeAddress(t *testing.T) {
	got, err := NormalizeAddress(" 0xABCDEF0000000000000000000000000000000123 ")
	require.NoError(t, err)
	require.Equal(t, "0xabcdef0000000000000000000000000000000123", got)
	for _, address := range []string{"", "0x123", "0xgggggg0000000000000000000000000000000123"} {
		_, err := NormalizeAddress(address)
		require.True(t, errors.Is(err, ErrInvalidAddress))
	}
}

func TestParseAmount(t *testing.T) {
	for text, want := range map[string]*big.Rat{
		"4.8771":       big.NewRat(48771, 10000),
		"0.0":          big.NewRat(0, 1),
		"1.25e-2":      big.NewRat(1, 80),
		"-2990.763675": big.NewRat(-2990763675, 1000000),
	} {
		got, err := ParseAmount(text)
		require.NoError(t, err)
		require.Zero(t, got.Cmp(want))
	}
	for _, text := range []string{"", "not-a-number", "1/2", "+1", "1.", " 1", "1e", "1e+", "-"} {
		_, err := ParseAmount(text)
		require.Error(t, err, text)
	}
}

func TestDedicatedInfoEndpoint(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/key%2Fprefix/custom/?token=test", r.URL.RequestURI())
		require.Equal(t, http.MethodPost, r.Method)
		_, err := io.WriteString(w, "[]")
		require.NoError(t, err)
	}))
	defer server.Close()
	client, err := NewDedicatedInfoClient(" "+server.URL+"/key%2Fprefix/custom/?token=test ", WithHTTPClient(server.Client()))
	require.NoError(t, err)
	_, err = client.ExtraAgents(t.Context(), common.Address{})
	require.NoError(t, err)
	for _, endpoint := range []string{MainnetInfoURL, "https://api.hyperliquid-testnet.xyz/info",
		"http://localhost:3000", "https://node.example/custom#fragment",
	} {
		client, err := NewDedicatedInfoClient(endpoint)
		require.NoError(t, err)
		require.Equal(t, endpoint, client.endpoint)
	}
	for _, endpoint := range []string{"", "relative/path", "https:///secret/info", "https://node.example/%invalid/info", "ftp://node.example"} {
		client, err := NewDedicatedInfoClient(endpoint)
		require.Nil(t, client)
		require.EqualError(t, err, "hyperliquid info endpoint must be an absolute HTTP or HTTPS URL")
	}
}

func TestSpotMarketContextIdentity(t *testing.T) {
	rows := []SpotAssetCtx{{Coin: "@9"}, {Coin: "HYPE/USDC"}, {Coin: ""}, {Coin: "@9"}, {Coin: "@9"}}
	markets := IndexSpotMarketContexts(rows)
	unique, err := markets.Lookup("HYPE/USDC")
	require.NoError(t, err)
	require.Same(t, &rows[1], unique)
	_, err = markets.Lookup("@9")
	require.ErrorContains(t, err, "duplicate")
	for _, name := range []string{"@1", ""} {
		_, err := markets.Lookup(name)
		require.ErrorContains(t, err, "no spot context")
	}
}
