package hyperliquid

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

func TestInfoRequestWireShapes(t *testing.T) {
	user := common.HexToAddress("0xABCDEF0000000000000000000000000000000123")
	source := common.HexToAddress("0x000000000000000000000000000000000000BEEF")
	end := int64(200)
	const u = `"user":"0xabcdef0000000000000000000000000000000123"`
	for want, request := range map[string]InfoRequest{
		`{"type":"clearinghouseState",` + u + `,"dex":""}`:                                            ClearinghouseStateRequest(user, ""),
		`{"type":"clearinghouseState",` + u + `,"dex":"xyz"}`:                                         ClearinghouseStateRequest(user, "xyz"),
		`{"type":"spotClearinghouseState",` + u + `}`:                                                 SpotClearinghouseStateRequest(user),
		`{"type":"userAbstraction",` + u + `}`:                                                        UserAbstractionRequest(user),
		`{"type":"preTransferCheck",` + u + `,"source":"0x000000000000000000000000000000000000beef"}`: PreTransferCheckRequest(source, user),
		`{"type":"extraAgents",` + u + `}`:                                                            ExtraAgentsRequest(user),
		`{"type":"userRateLimit",` + u + `}`:                                                          UserRateLimitRequest(user),
		`{"type":"maxBuilderFee",` + u + `,"builder":"0x000000000000000000000000000000000000beef"}`:   MaxBuilderFeeRequest(user, source),
		`{"type":"orderStatus",` + u + `,"oid":"0xc1"}`:                                               OrderStatusRequest(user, "0xc1"),
		`{"type":"orderStatus",` + u + `,"oid":0}`:                                                    OrderStatusRequest(user, uint64(0)),
		`{"type":"userNonFundingLedgerUpdates",` + u + `,"startTime":0}`:                              NonFundingLedgerUpdatesRequest(user, 0, nil),
		`{"type":"userNonFundingLedgerUpdates",` + u + `,"startTime":123,"endTime":200}`:              NonFundingLedgerUpdatesRequest(user, 123, &end),
		`{"type":"meta"}`:                        PerpMetaRequest(),
		`{"type":"metaAndAssetCtxs","dex":""}`:   PerpMetaAndAssetCtxsRequest(""),
		`{"type":"metaAndAssetCtxs","dex":"km"}`: PerpMetaAndAssetCtxsRequest("km"),
		`{"type":"perpCategories"}`:              PerpCategoriesRequest(),
		`{"type":"spotMeta"}`:                    SpotMetaRequest(),
		`{"type":"spotMetaAndAssetCtxs"}`:        SpotMetaAndAssetCtxsRequest(),
	} {
		got, err := json.Marshal(request)
		require.NoError(t, err)
		require.JSONEq(t, want, string(got))
	}
}

func TestPerpMarketReads(t *testing.T) {
	user := common.HexToAddress("0xABCDEF0000000000000000000000000000000123")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		var response string
		switch request["type"] + "/" + request["dex"] {
		case "metaAndAssetCtxs/km":
			response = `[{"universe":[{"name":"km:OLD","isDelisted":true},{"name":"km:EUR","szDecimals":2,"maxLeverage":20,"marginMode":"noCross"}],"collateralToken":268},` +
				`[{"markPx":null,"dayNtlVlm":"0","openInterest":"0","funding":"0"},{"markPx":"1.17","midPx":null,"oraclePx":"1.169","prevDayPx":"1.16","dayNtlVlm":"12.5","openInterest":"300","funding":"-0.0000125"}]]`
		case "perpCategories/":
			response = `[["BTC","crypto"],["xyz:TSLA","stocks"],["km:NEW",null]]`
		case "clearinghouseState/xyz":
			require.Equal(t, "0xabcdef0000000000000000000000000000000123", request["user"])
			response = `{"marginSummary":{"accountValue":"10"},"withdrawable":"4","assetPositions":[],"time":1}`
		default:
			t.Errorf("unexpected request %v", request)
		}
		_, err := io.WriteString(w, response)
		require.NoError(t, err)
	}))
	defer server.Close()
	client := newInfoClient(server.URL, WithHTTPClient(server.Client()))

	meta, contexts, err := client.PerpMetaAndAssetCtxs(context.Background(), "km")
	require.NoError(t, err)
	require.Equal(t, uint32(268), *meta.CollateralToken)
	require.Len(t, meta.Universe, 2)
	require.Nil(t, meta.Universe[0].SizeDecimals, "missing precision stays distinguishable from zero")
	require.Nil(t, meta.Universe[0].MarginMode, "an omitted margin mode is the venue's normal mode")
	require.Equal(t, PerpMarginNoCross, *meta.Universe[1].MarginMode)
	require.Equal(t, 2, *meta.Universe[1].SizeDecimals)
	require.Len(t, contexts, 2)
	require.Nil(t, contexts[0].MarkPx)
	require.Equal(t, PerpAssetCtx{DayNtlVlm: "12.5", Funding: "-0.0000125", OpenInterest: "300", MarkPx: new("1.17"), OraclePx: new("1.169"), PrevDayPx: new("1.16")}, contexts[1])

	categories, err := client.PerpCategories(context.Background())
	require.NoError(t, err)
	require.Equal(t, []PerpCategory{{"BTC", "crypto"}, {"xyz:TSLA", "stocks"}, {"km:NEW", ""}}, categories)

	state, err := client.DexClearinghouseState(context.Background(), user, "xyz")
	require.NoError(t, err)
	require.Equal(t, "4", state.Withdrawable)

	_, _, err = DecodePerpMetaAndAssetCtxs([]json.RawMessage{json.RawMessage(`{}`)})
	require.ErrorContains(t, err, "metaAndAssetCtxs returned 1 elements, want 2")
	for _, pair := range []string{`[["xyz:A"]]`, `[["xyz:A","stocks","extra"]]`, `[["xyz:A",42]]`, `[null]`} {
		var out []PerpCategory
		require.Error(t, json.Unmarshal([]byte(pair), &out), pair)
	}
}
