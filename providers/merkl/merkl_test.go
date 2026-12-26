package merkl

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	utilshttp "github.com/superform-xyz/superform-go-utils/pkg/http_client"
)

func mustNew(t *testing.T, opts ...Option) Client {
	t.Helper()
	c, err := New(opts...)
	require.NoError(t, err)
	return c
}

func TestGetOpportunities(t *testing.T) {
	t.Parallel()

	var gotMainProtocol string
	var gotChainID string
	var gotAPIKey string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/v4/opportunities", r.URL.Path)
		gotMainProtocol = r.URL.Query().Get("mainProtocolId")
		gotChainID = r.URL.Query().Get("chainId")
		gotAPIKey = r.Header.Get(apiKeyHeader)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{
				"id": "9366490728830419848",
				"name": "Hold superUSDC across 3 chains",
				"type": "ERC20LOGPROCESSOR",
				"chainId": 8453,
				"identifier": "opaque",
				"status": "LIVE",
				"action": "HOLD",
				"apr": 2.5,
				"aprRecord": {
					"cumulated": 2.5,
					"timestamp": "2026-06-16T00:00:00.000Z",
					"breakdowns": [{"identifier": "campaign-a", "type": "CAMPAIGN", "distributionType": "FIX_REWARD_VALUE_PER_LIQUIDITY_VALUE", "value": 2.5}]
				},
				"nativeAprRecord": {
					"title": "Native APR",
					"description": "Underlying native yield",
					"value": 5.5,
					"timestamp": "2026-06-16T00:00:00.000Z"
				},
				"tokens": [{"chainId": 8453, "address": "0xabc", "symbol": "superUSDC", "icon": "https://example.com/icon.png", "decimals": 6, "price": 1}],
				"rewardsRecord": {
					"total": 100,
					"breakdowns": [{
						"campaignId": "campaign-a",
						"distributionType": "FIX_REWARD_VALUE_PER_LIQUIDITY_VALUE",
						"amount": "1000000000000000000",
						"token": {"chainId": 8453, "address": "0xdef", "symbol": "SUP", "decimals": 18, "price": 0.42},
						"value": 100,
						"onChainCampaignId": "0x123"
					}]
				}
			}
		]`))
	}))
	defer srv.Close()

	c := mustNew(t, WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithAPIKey(" test-key "))
	opps, err := c.GetOpportunities(context.Background(), 8453, 100, "superform")
	require.NoError(t, err)
	require.Len(t, opps, 1)

	assert.Equal(t, "superform", gotMainProtocol)
	assert.Equal(t, "8453", gotChainID)
	assert.Equal(t, "test-key", gotAPIKey)
	assert.Equal(t, "9366490728830419848", opps[0].ID)
	assert.Equal(t, "Native APR", opps[0].NativeAPRRecord.Title)
	assert.Equal(t, "superUSDC", opps[0].Tokens[0].Symbol)
	assert.Equal(t, "0x123", opps[0].RewardsRecord.Breakdowns[0].OnChainCampaignID)
	assert.Equal(t, 18, opps[0].RewardsRecord.Breakdowns[0].Token.Decimals)
	assert.Equal(t, 0.42, opps[0].RewardsRecord.Breakdowns[0].Token.Price)
}

func TestNewAppliesTransportWrapperWithMerklDefaults(t *testing.T) {
	t.Parallel()

	wrapped := false
	c := mustNew(t, WithTransportWrapper(func(base http.RoundTripper) http.RoundTripper {
		require.NotNil(t, base)
		wrapped = true
		return base
	}))

	merklClient := c.(*client)
	require.NotNil(t, merklClient.httpClient)
	require.NotNil(t, merklClient.httpClient.Client)
	require.True(t, wrapped)
	assert.Equal(t, defaultTimeout, merklClient.httpClient.Timeout)

	transport, ok := merklClient.httpClient.Transport.(*utilshttp.Transport)
	require.True(t, ok)
	assert.Equal(t, defaultMaxRetries+1, transport.MaxRetries)
	assert.Equal(t, defaultRetryDelay, transport.RetryDelay)
}

func TestListOpportunitiesBuildsQuery(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/v4/opportunities", r.URL.Path)
		require.Equal(t, "8453", r.URL.Query().Get("chainId"))
		require.Equal(t, "50", r.URL.Query().Get("items"))
		require.Equal(t, "2", r.URL.Query().Get("page"))
		require.Equal(t, "superform", r.URL.Query().Get("mainProtocolId"))
		require.Equal(t, OpportunityStatusLive, r.URL.Query().Get("status"))
		require.Equal(t, "true", r.URL.Query().Get("campaigns"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{
				"id": "opp-1",
				"campaigns": [{
					"campaignId": "campaign-a",
					"onChainCampaignId": "onchain-a",
					"type": "FIX_REWARD_VALUE_PER_LIQUIDITY_VALUE",
					"computeChainId": 8453,
					"distributionChainId": 1,
					"startTimestamp": 10,
					"endTimestamp": 20,
					"apr": 1.25,
					"dailyRewards": 12.5,
					"rewardToken": {"chainId": 1, "address": "0xdef", "symbol": "SUP", "decimals": 18, "price": 0.42}
				}],
				"earliestCampaignStart": "10",
				"latestCampaignEnd": "20"
			}
		]`))
	}))
	defer srv.Close()

	c := mustNew(t, WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	opps, err := c.ListOpportunities(context.Background(), OpportunityQuery{
		ChainID:        8453,
		Items:          50,
		Page:           2,
		MainProtocolID: "superform",
		Status:         OpportunityStatusLive,
		Campaigns:      true,
	})
	require.NoError(t, err)
	require.Len(t, opps, 1)

	require.Len(t, opps[0].Campaigns, 1)
	assert.Equal(t, "onchain-a", opps[0].Campaigns[0].OnChainCampaignID)
	assert.Equal(t, 18, opps[0].Campaigns[0].RewardToken.Decimals)
	assert.Equal(t, 0.42, opps[0].Campaigns[0].RewardToken.Price)
	assert.Equal(t, "10", opps[0].EarliestCampaignStart)
	assert.Equal(t, "20", opps[0].LatestCampaignEnd)
}

func TestListOpportunitiesDecodesCampaignWindowStrings(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{
				"id": "opp-1",
				"earliestCampaignStart": "1782684000",
				"latestCampaignEnd": "1785276000"
			}
		]`))
	}))
	defer srv.Close()

	c := mustNew(t, WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	opps, err := c.ListOpportunities(context.Background(), OpportunityQuery{ChainID: 8453})
	require.NoError(t, err)
	require.Len(t, opps, 1)

	assert.Equal(t, "1782684000", opps[0].EarliestCampaignStart)
	assert.Equal(t, "1785276000", opps[0].LatestCampaignEnd)
}

func TestListAllOpportunitiesDistinguishesNullFromEmpty(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		firstFull bool
		lastPage  string
		wantError bool
	}{
		{"null first page", false, "null", true},
		{"null after full page", true, "null", true},
		{"empty first page", false, "[]", false},
		{"empty after full page", true, "[]", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.firstFull && r.URL.Query().Get("page") == "0" {
					_, _ = w.Write([]byte(`[{"id":"a"}]`))
					return
				}
				_, _ = w.Write([]byte(tc.lastPage))
			}))
			defer srv.Close()

			c := mustNew(t, WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
			opps, err := c.ListAllOpportunities(t.Context(), OpportunityQuery{Items: 1})
			if tc.wantError {
				var invalid *ResponseError
				require.ErrorAs(t, err, &invalid)
				require.Nil(t, opps)
				return
			}
			require.NoError(t, err)
			if tc.firstFull {
				require.Equal(t, []Opportunity{{ID: "a"}}, opps)
			} else {
				require.Empty(t, opps)
			}
		})
	}
}

func TestListAllOpportunitiesPaginates(t *testing.T) {
	t.Parallel()

	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages = append(pages, r.URL.Query().Get("page"))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("page") {
		case "0":
			_, _ = w.Write([]byte(`[{"id":"a"},{"id":"b"}]`))
		default:
			_, _ = w.Write([]byte(`[{"id":"c"}]`))
		}
	}))
	defer srv.Close()

	c := mustNew(t, WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	opps, err := c.ListAllOpportunities(context.Background(), OpportunityQuery{ChainID: 1, Items: 2})
	require.NoError(t, err)

	assert.Equal(t, []string{"0", "1"}, pages)
	require.Len(t, opps, 3)
	assert.Equal(t, "c", opps[2].ID)
}

func TestGetOpportunitiesPaginates(t *testing.T) {
	t.Parallel()

	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages = append(pages, r.URL.Query().Get("page"))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("page") {
		case "0":
			_, _ = w.Write([]byte(`[{"id":"a"},{"id":"b"}]`))
		default:
			_, _ = w.Write([]byte(`[{"id":"c"}]`))
		}
	}))
	defer srv.Close()

	c := mustNew(t, WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	opps, err := c.GetOpportunities(context.Background(), 1, 2, "")
	require.NoError(t, err)

	assert.Equal(t, []string{"0", "1"}, pages)
	require.Len(t, opps, 3)
	assert.Equal(t, "c", opps[2].ID)
}

func TestCountOpportunitiesBuildsQuery(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/v4/opportunities/count", r.URL.Path)
		require.Equal(t, "8453", r.URL.Query().Get("chainId"))
		require.Equal(t, "superform", r.URL.Query().Get("mainProtocolId"))
		require.Equal(t, OpportunityStatusLive, r.URL.Query().Get("status"))
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(`12`))
	}))
	defer srv.Close()

	c := mustNew(t, WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	count, err := c.CountOpportunities(context.Background(), OpportunityCountQuery{
		ChainID:        8453,
		MainProtocolID: "superform",
		Status:         OpportunityStatusLive,
	})
	require.NoError(t, err)
	assert.Equal(t, 12, count)
}

func TestGetUserRewards(t *testing.T) {
	t.Parallel()

	var gotPath string
	var gotChainID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotChainID = r.URL.Query().Get("chainId")
		assert.Empty(t, r.Header.Get(apiKeyHeader))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{
				"chain": { "id": 8453, "name": "Base" },
				"rewards": [
					{
						"root": "0xroot",
						"distributionChainId": 8453,
						"recipient": "0xUser",
						"amount": "1000",
						"claimed": "200",
						"pending": "800",
						"proofs": ["0xproof"],
						"token": { "address": "0xToken", "chainId": 8453, "symbol": "ARB", "decimals": 18, "price": 1.23 },
						"breakdowns": [{"root":"0xroot","distributionChainId":8453,"reason":"test","amount":"1000","claimed":"200","pending":"800","campaignId":"campaign","subCampaignId":"sub"}]
					}
				]
			}
		]`))
	}))
	defer srv.Close()

	c := mustNew(t, WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	rewards, err := c.GetUserRewards(context.Background(), "0xUser", 8453)
	require.NoError(t, err)
	require.Len(t, rewards, 1)

	assert.Equal(t, "/v4/users/0xUser/rewards", gotPath)
	assert.Equal(t, "8453", gotChainID)
	assert.Equal(t, "0xroot", rewards[0].Rewards[0].Root)
	assert.Equal(t, []string{"0xproof"}, rewards[0].Rewards[0].Proofs)
	assert.Equal(t, uint32(18), rewards[0].Rewards[0].Token.Decimals)
}

func TestGetLiveRoots(t *testing.T) {
	t.Parallel()

	var gotPath string
	var gotAPIKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAPIKey = r.Header.Get(apiKeyHeader)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"8453":{"live":"0xroot"}}`))
	}))
	defer srv.Close()

	c := mustNew(t, WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithAPIKey("secret"))
	roots, err := c.GetLiveRoots(context.Background())
	require.NoError(t, err)

	assert.Equal(t, "/v4/roots/live", gotPath)
	assert.Equal(t, "secret", gotAPIKey)
	assert.Equal(t, "0xroot", roots["8453"].Live)
}

func TestGetUserRewards_RequiresUser(t *testing.T) {
	t.Parallel()

	c := mustNew(t)
	_, err := c.GetUserRewards(context.Background(), " ", 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "requires user address")
}

// Merkl answers this endpoint with HTTP 400 when chainId is absent, so a zero
// chain id must fail here rather than issue a request that cannot succeed.
func TestGetUserRewards_RequiresChainID(t *testing.T) {
	t.Parallel()

	var requested bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requested = true
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	c := mustNew(t, WithBaseURL(srv.URL))
	_, err := c.GetUserRewards(context.Background(), "0xUser", 0)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "non-zero chain id")
	assert.False(t, requested, "a zero chain id must not reach Merkl")
}

func TestGetUserRewardsForChains_RequiresAtLeastOneChain(t *testing.T) {
	t.Parallel()

	var requested bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requested = true
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	c := mustNew(t, WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	_, err := c.GetUserRewardsForChains(context.Background(), "0xUser", nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least one chain id")
	assert.False(t, requested, "an empty chain list must not reach Merkl")
}

// Merkl accepts a repeated chainId parameter, so several chains cost one request.
func TestGetUserRewardsForChains_SendsOneRequestWithRepeatedChainID(t *testing.T) {
	t.Parallel()

	var requests int
	var gotChainIDs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		gotChainIDs = r.URL.Query()["chainId"]
		require.Equal(t, "/v4/users/0xUser/rewards", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"chain": {"id": 1, "name": "Ethereum"}, "rewards": []},
			{"chain": {"id": 8453, "name": "Base"}, "rewards": []}
		]`))
	}))
	defer srv.Close()

	c := mustNew(t, WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	rewards, err := c.GetUserRewardsForChains(context.Background(), "0xUser", []uint64{8453, 1, 8453})

	require.NoError(t, err)
	assert.Equal(t, 1, requests, "several chains must not fan out into several requests")
	// Deduplicated and ordered so the request is stable across calls.
	assert.Equal(t, []string{"1", "8453"}, gotChainIDs)
	require.Len(t, rewards, 2)
	assert.Equal(t, 8453, rewards[1].Chain.ID)
}

func TestGetUserRewardsDelegatesToSingleChain(t *testing.T) {
	t.Parallel()

	var gotChainIDs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotChainIDs = r.URL.Query()["chainId"]
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	c := mustNew(t, WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	_, err := c.GetUserRewards(context.Background(), "0xUser", 42161)

	require.NoError(t, err)
	assert.Equal(t, []string{"42161"}, gotChainIDs)
}

func TestNon2xx(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	defer srv.Close()

	c := mustNew(t, WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	_, err := c.GetLiveRoots(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "status 502")
}
