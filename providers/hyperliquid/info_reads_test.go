package hyperliquid

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

func TestAdditionalInfoReadsReturnFactsWithoutEligibilityPolicy(t *testing.T) {
	user := common.HexToAddress("0xABCDEF0000000000000000000000000000000123")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var request map[string]json.RawMessage
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		var kind string
		require.NoError(t, json.Unmarshal(request["type"], &kind))
		if kind != "meta" {
			require.JSONEq(t, `"`+strings.ToLower(user.Hex())+`"`, string(request["user"]))
		}
		var response string
		switch kind {
		case "meta":
			response = `{"universe":[{"name":"OLD","szDecimals":9,"isDelisted":true},{"name":"ETH","szDecimals":4,"maxLeverage":50}]}`
		case "userRateLimit":
			response = `{"nRequestsCap":10,"nRequestsUsed":12,"cumVlm":9007199254740993.000000001}`
		case "extraAgents":
			response = `[{"address":"malformed-provider-address","name":"unknown","validUntil":-1},{"address":"0xABCDEF0000000000000000000000000000000123","name":"active","validUntil":100}]`
		case "userAbstraction":
			response = `"futureAccountMode"`
		case "spotClearinghouseState":
			response = `{"balances":[{"token":0,"total":"1","hold":"0"},{"coin":"+1230"}],"tokenToAvailableAfterMaintenance":[[0,"1.000000001"]]}`
		case "preTransferCheck":
			require.Equal(t, `"0x000000000000000000000000000000000000beef"`, string(request["source"]))
			response = `{"isSanctioned":true,"fee":null}`
		case "orderStatus":
			require.Equal(t, `"0xclient-id"`, string(request["oid"]))
			response = `{"status":"order","order":{"status":"futureVenueStatus","order":{"oid":18446744073709551615,"cloid":"0xclient-id","origSz":"1.20","sz":"0.2","isTrigger":false,"reduceOnly":true,"timestamp":100,"futureField":true}}}`
		case "userFills":
			require.Len(t, request, 2)
			response = `[{"oid":19,"tid":7,"px":"30.0","sz":"7.29","time":150}]`
		case "userFillsByTime":
			require.Equal(t, "100", string(request["startTime"]))
			require.Equal(t, "200", string(request["endTime"]))
			response = `[{"oid":18446744073709551615,"tid":4,"px":"1.234567890123456789","sz":"1.0","time":150}]`
		default:
			t.Errorf("unexpected request %q", kind)
		}
		_, err := io.WriteString(w, response)
		require.NoError(t, err)
	}))
	defer server.Close()
	client := newInfoClient(server.URL, WithHTTPClient(server.Client()))
	meta, err := client.PerpMeta(context.Background())
	require.NoError(t, err)
	require.Len(t, meta.Universe, 2)
	require.True(t, meta.Universe[0].Delisted)
	require.Equal(t, 9, *meta.Universe[0].SizeDecimals, "SDK does not apply app market eligibility")
	budget, err := client.UserRateLimit(context.Background(), user)
	require.NoError(t, err)
	require.Equal(t, int64(10), *budget.Cap)
	require.Equal(t, int64(12), *budget.Used, "SDK does not reserve or reinterpret allowance")
	require.Equal(t, "9007199254740993.000000001", budget.CumVlm)
	agents, err := client.RawExtraAgents(context.Background(), user)
	require.NoError(t, err)
	require.Len(t, agents, 2)
	require.Equal(t, "malformed-provider-address", agents[0].Address)
	require.Equal(t, int64(-1), agents[0].ValidUntil)
	require.Equal(t, "0xABCDEF0000000000000000000000000000000123", agents[1].Address, "raw facts retain original case")
	status, err := client.OrderStatus(context.Background(), user, "0xclient-id")
	require.NoError(t, err)
	require.Equal(t, "futureVenueStatus", status.Order.Status)
	require.Equal(t, uint64(18446744073709551615), status.Order.Order.OrderID)
	require.Equal(t, "1.20", status.Order.Order.OriginalSize)
	require.Equal(t, "0.2", status.Order.Order.RemainingSize)
	require.Equal(t, new(false), status.Order.Order.IsTrigger)
	require.Equal(t, new(true), status.Order.Order.ReduceOnly)
	require.EqualValues(t, 100, status.Order.Order.Timestamp)
	fills, err := client.UserFillsByTime(t.Context(), user, 100, new(int64(200)))
	require.NoError(t, err)
	require.Equal(t, []UserFill{{OrderID: 18446744073709551615, TradeID: 4, Price: "1.234567890123456789", Size: "1.0", Time: 150}}, fills)
	recent, err := client.UserFills(t.Context(), user)
	require.NoError(t, err)
	require.Equal(t, []UserFill{{OrderID: 19, TradeID: 7, Price: "30.0", Size: "7.29", Time: 150}}, recent)
	require.Contains(t, string(status.Raw), `"futureField":true`)
	marshaled, err := json.Marshal(status)
	require.NoError(t, err)
	require.NotContains(t, string(marshaled), "futureField", "retained raw provider prose is not included in typed evidence by default")
	mode, err := client.UserAbstraction(context.Background(), user)
	require.NoError(t, err)
	require.Equal(t, "futureAccountMode", mode)
	check, err := client.PreTransferCheck(context.Background(), common.HexToAddress("0xbeef"), user)
	require.NoError(t, err)
	require.True(t, check.IsSanctioned)
	require.Nil(t, check.Fee)
	state, err := client.SpotClearinghouseStateWithMaintenance(context.Background(), user)
	require.NoError(t, err)
	require.Len(t, state.Balances, 2)
	require.Equal(t, uint64(0), *state.Balances[0].Token)
	require.Nil(t, state.Balances[1].Token)
	limits, err := state.MaintenanceHeadroom()
	require.NoError(t, err)
	require.Equal(t, "1.000000001", limits[0].FloatString(9))
	require.Equal(t, int32(9), calls.Load())
}

func TestDecodeSpotMetaAndAssetCtxsWithoutTransport(t *testing.T) {
	meta, contexts, err := DecodeSpotMetaAndAssetCtxs([]json.RawMessage{
		json.RawMessage(`{"tokens":[{"name":"HYPE","index":150,"weiDecimals":8}]}`),
		json.RawMessage(`[{"coin":"@107","midPx":null,"markPx":"24.123456789"}]`),
	})
	require.NoError(t, err)
	require.Equal(t, int64(150), meta.Tokens[0].Index)
	require.Equal(t, "@107", contexts[0].Coin)
	require.Nil(t, contexts[0].MidPx)
	require.Equal(t, "24.123456789", *contexts[0].MarkPx)
	_, _, err = DecodeSpotMetaAndAssetCtxs([]json.RawMessage{json.RawMessage(`{}`)})
	require.ErrorContains(t, err, "returned 1 elements, want 2")
}

func TestMaxBuilderFeeReadsUnsignedScalar(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		want    MaxBuilderFeeRate
		invalid bool
	}{
		{raw: "0"}, {raw: "100", want: 100},
		{raw: "null", invalid: true}, {raw: "-1", invalid: true},
		{raw: `"100"`, invalid: true}, {raw: "1.5", invalid: true},
		{raw: "18446744073709551616", invalid: true},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			doer := doerFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.raw))}, nil
			})
			client := newInfoClient("https://gateway.example/info", WithHTTPClient(doer))
			rate, err := client.MaxBuilderFee(t.Context(), common.Address{1}, common.Address{2})
			if tc.invalid {
				var requestErr *RequestError
				require.ErrorAs(t, err, &requestErr)
				require.Equal(t, ErrorDecode, requestErr.Kind)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, rate)
		})
	}
}

func TestUserRateLimitRetainsMissingCounters(t *testing.T) {
	var limit UserRateLimit
	require.NoError(t, json.Unmarshal([]byte(`{"cumVlm":""}`), &limit))
	require.Nil(t, limit.Cap)
	require.Nil(t, limit.Used)
	require.Empty(t, limit.CumVlm)
}

func TestLedgerPagePreservesHashlessRepeatedAndUnorderedRows(t *testing.T) {
	for _, withEnd := range []bool{false, true} {
		t.Run(map[bool]string{false: "without end", true: "with end"}[withEnd], func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var request map[string]json.RawMessage
				require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
				require.Equal(t, `"userNonFundingLedgerUpdates"`, string(request["type"]))
				require.Equal(t, `123`, string(request["startTime"]))
				end, exists := request["endTime"]
				require.Equal(t, withEnd, exists)
				if withEnd {
					require.Equal(t, `200`, string(end))
				}
				// A raw page imposes no fixed 500-row contract or global dedup.
				row := `{"time":125,"delta":{"type":"deposit","usdc":1.000000001}}`
				_, err := io.WriteString(w, `[`+strings.Repeat(row+`,`, 500)+`{"time":124,"delta":{"type":"future","newField":1}}]`)
				require.NoError(t, err)
			}))
			defer server.Close()
			var end *int64
			if withEnd {
				value := int64(200)
				end = &value
			}
			page, err := newInfoClient(server.URL, WithHTTPClient(server.Client())).NonFundingLedgerUpdatesPage(context.Background(), common.Address{}, 123, end)
			require.NoError(t, err)
			require.Len(t, page, 501)
			require.Empty(t, page[0].Hash)
			require.Equal(t, "1.000000001", page[0].Delta.Usdc)
			require.Equal(t, page[0], page[1])
			require.Equal(t, int64(124), page[500].Time)
			require.Contains(t, string(page[500].Delta.Raw), `"newField":1`)
			require.Equal(t, int32(1), calls.Load())
		})
	}
}

func TestOrderStatusSendsNumericOrderIDWithoutFloatConversion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]json.RawMessage
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		require.Equal(t, `18446744073709551615`, string(request["oid"]))
		_, err := io.WriteString(w, `{"status":"unknownOid"}`)
		require.NoError(t, err)
	}))
	defer server.Close()
	status, err := newInfoClient(server.URL, WithHTTPClient(server.Client())).OrderStatus(context.Background(), common.Address{}, uint64(18446744073709551615))
	require.NoError(t, err)
	require.Equal(t, "unknownOid", status.Status)
	require.Nil(t, status.Order)
}

func TestMaintenanceHeadroomRejectsInvalidEntries(t *testing.T) {
	for _, raw := range []string{`[[null,"1"]]`, `[[0,"1"],[0,"2"]]`, `[[0]]`, `[[0,"bad"]]`} {
		var state SpotStateWithMaintenance
		require.NoError(t, json.Unmarshal([]byte(raw), &state.TokenToAvailableAfterMaintenance))
		limits, err := state.MaintenanceHeadroom()
		require.Error(t, err, raw)
		require.Nil(t, limits)
	}
}
