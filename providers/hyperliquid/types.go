package hyperliquid

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
)

// Numeric HTTP fields retain the venue's decimal text. No price, PnL, or
// account eligibility is inferred by these wire types.
type MarginSummary struct {
	AccountValue    string `json:"accountValue"`
	TotalNtlPos     string `json:"totalNtlPos"`
	TotalRawUsd     string `json:"totalRawUsd"`
	TotalMarginUsed string `json:"totalMarginUsed"`
}

type Position struct {
	Coin          string  `json:"coin"`
	Szi           string  `json:"szi"`
	EntryPx       *string `json:"entryPx"`
	PositionValue string  `json:"positionValue"`
	UnrealizedPnl string  `json:"unrealizedPnl"`
	MarginUsed    string  `json:"marginUsed"`
	LiquidationPx *string `json:"liquidationPx"`
}

type AssetPosition struct {
	Type     string   `json:"type"`
	Position Position `json:"position"`
}

type PerpState struct {
	MarginSummary              MarginSummary   `json:"marginSummary"`
	CrossMarginSummary         MarginSummary   `json:"crossMarginSummary"`
	CrossMaintenanceMarginUsed string          `json:"crossMaintenanceMarginUsed"`
	Withdrawable               string          `json:"withdrawable"`
	AssetPositions             []AssetPosition `json:"assetPositions"`
	Time                       int64           `json:"time"`
}

// SpotBalance amounts are decimal strings, not precompile wei amounts.
type SpotBalance struct {
	Coin     string `json:"coin"`
	Token    int64  `json:"token"`
	Hold     string `json:"hold"`
	Total    string `json:"total"`
	EntryNtl string `json:"entryNtl"`
}

type SpotState struct {
	Balances []SpotBalance `json:"balances"`
}

// SpotStateWithMaintenance preserves the distinction between an omitted token
// index and USDC (index zero) as well as missing versus empty lists.
type SpotStateWithMaintenance struct {
	Balances                         []IndexedSpotBalance `json:"balances"`
	TokenToAvailableAfterMaintenance [][]json.RawMessage  `json:"tokenToAvailableAfterMaintenance"`
}

// IndexedSpotBalance holds the venue's optional token index and decimal amounts.
type IndexedSpotBalance struct {
	Token *uint64 `json:"token"`
	Total string  `json:"total"`
	Hold  string  `json:"hold"`
}

// MaintenanceHeadroom indexes the venue's [token, amount] pairs, retaining
// decimal precision. A missing list returns nil, an empty list an empty map.
func (s SpotStateWithMaintenance) MaintenanceHeadroom() (map[uint64]*big.Rat, error) {
	if s.TokenToAvailableAfterMaintenance == nil {
		return nil, nil
	}
	headroom := make(map[uint64]*big.Rat, len(s.TokenToAvailableAfterMaintenance))
	for _, pair := range s.TokenToAvailableAfterMaintenance {
		var token *uint64
		var amount string
		if len(pair) != 2 || json.Unmarshal(pair[0], &token) != nil || token == nil || json.Unmarshal(pair[1], &amount) != nil {
			return nil, fmt.Errorf("invalid maintenance headroom entry")
		}
		if _, duplicate := headroom[*token]; duplicate {
			return nil, fmt.Errorf("duplicate maintenance headroom for token %d", *token)
		}
		limit, err := ParseAmount(amount)
		if err != nil {
			return nil, fmt.Errorf("parsing maintenance headroom for token %d: %w", *token, err)
		}
		headroom[*token] = limit
	}
	return headroom, nil
}

// TransferCheck contains the venue's quoted fee and sanctions status.
type TransferCheck struct {
	Fee          *string `json:"fee"`
	IsSanctioned bool    `json:"isSanctioned"`
}

type ExtraAgent struct {
	Address    common.Address `json:"address"`
	Name       string         `json:"name"`
	ValidUntil int64          `json:"validUntil"`
}

// RawExtraAgent preserves the venue's address text, including malformed values,
// so callers can apply their own validation or approval policy per row.
type RawExtraAgent struct {
	Address    string `json:"address"`
	Name       string `json:"name"`
	ValidUntil int64  `json:"validUntil"`
}

// PerpMeta is the raw perpetual market metadata; universe position is the
// venue's asset index within the exchange. No market eligibility is inferred.
type PerpMeta struct {
	Universe []PerpMarket `json:"universe"`
	// CollateralToken is the exchange's spot collateral token index, when published.
	CollateralToken *uint32 `json:"collateralToken"`
}

// PerpMarket retains missing precision and margin mode as nil rather than defaulting them.
type PerpMarket struct {
	Name         string  `json:"name"`
	SizeDecimals *int    `json:"szDecimals"`
	Delisted     bool    `json:"isDelisted"`
	MaxLeverage  int     `json:"maxLeverage"`
	OnlyIsolated bool    `json:"onlyIsolated"`
	MarginMode   *string `json:"marginMode"`
}

// Perp margin modes. The venue omits marginMode for normal markets.
const (
	PerpMarginNormal         = "normal"
	PerpMarginNoCross        = "noCross"
	PerpMarginStrictIsolated = "strictIsolated"
)

// PerpAssetCtx is a perp market's live context, aligned by index with PerpMeta.Universe.
// Decimal text is retained; delisted slots may carry null prices.
type PerpAssetCtx struct {
	DayNtlVlm    string  `json:"dayNtlVlm"`
	Funding      string  `json:"funding"`
	OpenInterest string  `json:"openInterest"`
	MarkPx       *string `json:"markPx"`
	MidPx        *string `json:"midPx"`
	OraclePx     *string `json:"oraclePx"`
	PrevDayPx    *string `json:"prevDayPx"`
}

// PerpCategory is one published [market, label] pair. Market is the full symbol, prefixed with
// its exchange for builder markets; a null label decodes as empty.
type PerpCategory struct {
	Market string
	Label  string
}

func (p *PerpCategory) UnmarshalJSON(data []byte) error {
	var pair []string
	if err := json.Unmarshal(data, &pair); err != nil {
		return err
	}
	if len(pair) != 2 {
		return fmt.Errorf("perp category has %d elements, want 2", len(pair))
	}
	*p = PerpCategory{Market: pair[0], Label: pair[1]}
	return nil
}

// MaxBuilderFeeRate is the approved rate in tenths of a basis point. Zero is a
// valid venue answer. A missing approval observation cannot establish that rate.
type MaxBuilderFeeRate uint64

func (r *MaxBuilderFeeRate) UnmarshalJSON(raw []byte) error {
	var rate *uint64
	if err := json.Unmarshal(raw, &rate); err != nil || rate == nil {
		return fmt.Errorf("hyperliquid: maxBuilderFee requires an unsigned integer")
	}
	*r = MaxBuilderFeeRate(*rate)
	return nil
}

// UserRateLimit retains missing counters as nil rather than interpreting them
// as an available request allowance.
type UserRateLimit struct {
	Cap    *int64 `json:"nRequestsCap"`
	Used   *int64 `json:"nRequestsUsed"`
	CumVlm string `json:"cumVlm"`
}

func (u *UserRateLimit) UnmarshalJSON(data []byte) error {
	var wire struct {
		Cap    *int64          `json:"nRequestsCap"`
		Used   *int64          `json:"nRequestsUsed"`
		CumVlm decimalWireText `json:"cumVlm"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*u = UserRateLimit{Cap: wire.Cap, Used: wire.Used, CumVlm: string(wire.CumVlm)}
	return nil
}

// OrderStatusResponse is a point-in-time venue fact, not an execution verdict.
type OrderStatusResponse struct {
	Status string            `json:"status"`
	Order  *OrderStatusEntry `json:"order"`
	Raw    json.RawMessage   `json:"-"`
}

func (s *OrderStatusResponse) UnmarshalJSON(data []byte) error {
	type wire OrderStatusResponse
	var decoded wire
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	decoded.Raw = bytes.Clone(data)
	*s = OrderStatusResponse(decoded)
	return nil
}

type OrderStatusEntry struct {
	Order           OrderStatusOrder `json:"order"`
	Status          string           `json:"status"`
	StatusTimestamp int64            `json:"statusTimestamp,omitempty"`
}

// These values describe an individual order in OrderStatusEntry.Status.
// OrderStatusResponse.Status separately identifies the lookup result.
// See https://hyperliquid.gitbook.io/hyperliquid-docs/for-developers/api/info-endpoint#query-order-status-by-oid-or-cloid.
const (
	OrderStatusOpen                                      = "open"
	OrderStatusFilled                                    = "filled"
	OrderStatusCanceled                                  = "canceled"
	OrderStatusTriggered                                 = "triggered"
	OrderStatusRejected                                  = "rejected"
	OrderStatusMarginCanceled                            = "marginCanceled"
	OrderStatusVaultWithdrawalCanceled                   = "vaultWithdrawalCanceled"
	OrderStatusOpenInterestCapCanceled                   = "openInterestCapCanceled"
	OrderStatusSelfTradeCanceled                         = "selfTradeCanceled"
	OrderStatusReduceOnlyCanceled                        = "reduceOnlyCanceled"
	OrderStatusSiblingFilledCanceled                     = "siblingFilledCanceled"
	OrderStatusDelistedCanceled                          = "delistedCanceled"
	OrderStatusLiquidatedCanceled                        = "liquidatedCanceled"
	OrderStatusScheduledCancel                           = "scheduledCancel"
	OrderStatusTickRejected                              = "tickRejected"
	OrderStatusMinTradeNtlRejected                       = "minTradeNtlRejected"
	OrderStatusPerpMarginRejected                        = "perpMarginRejected"
	OrderStatusReduceOnlyRejected                        = "reduceOnlyRejected"
	OrderStatusBadALOPxRejected                          = "badAloPxRejected"
	OrderStatusIOCCancelRejected                         = "iocCancelRejected"
	OrderStatusBadTriggerPxRejected                      = "badTriggerPxRejected"
	OrderStatusMarketOrderNoLiquidityRejected            = "marketOrderNoLiquidityRejected"
	OrderStatusPositionIncreaseAtOpenInterestCapRejected = "positionIncreaseAtOpenInterestCapRejected"
	OrderStatusPositionFlipAtOpenInterestCapRejected     = "positionFlipAtOpenInterestCapRejected"
	OrderStatusTooAggressiveAtOpenInterestCapRejected    = "tooAggressiveAtOpenInterestCapRejected"
	OrderStatusOpenInterestIncreaseRejected              = "openInterestIncreaseRejected"
	OrderStatusInsufficientSpotBalanceRejected           = "insufficientSpotBalanceRejected"
	OrderStatusOracleRejected                            = "oracleRejected"
	OrderStatusPerpMaxPositionRejected                   = "perpMaxPositionRejected"
)

type OrderStatusOrder struct {
	OrderID       uint64 `json:"oid"`
	Cloid         string `json:"cloid"`
	OriginalSize  string `json:"origSz,omitempty"`
	RemainingSize string `json:"sz,omitempty"`
	IsTrigger     *bool  `json:"isTrigger,omitempty"`
	ReduceOnly    *bool  `json:"reduceOnly,omitempty"`
	Timestamp     int64  `json:"timestamp,omitempty"`
}

// UserFill is an individual execution in a user's unaggregated fill history.
type UserFill struct {
	OrderID uint64 `json:"oid"`
	TradeID uint64 `json:"tid"`
	Price   string `json:"px"`
	Size    string `json:"sz"`
	Time    int64  `json:"time"`
}

type SpotToken struct {
	Name        string `json:"name"`
	Index       int64  `json:"index"`
	SzDecimals  int32  `json:"szDecimals"`
	WeiDecimals int32  `json:"weiDecimals"`
	EvmContract *struct {
		Address             string `json:"address"`
		EvmExtraWeiDecimals int32  `json:"evm_extra_wei_decimals"`
	} `json:"evmContract"`
}

type SpotPair struct {
	Name        string  `json:"name"`
	Tokens      []int64 `json:"tokens"`
	Index       int64   `json:"index"`
	IsCanonical bool    `json:"isCanonical"`
}

type SpotMeta struct {
	Tokens   []SpotToken `json:"tokens"`
	Universe []SpotPair  `json:"universe"`
}

type SpotAssetCtx struct {
	Coin      string  `json:"coin"` // spot market name, e.g. "@107"
	DayNtlVlm string  `json:"dayNtlVlm"`
	MarkPx    *string `json:"markPx"`
	MidPx     *string `json:"midPx"`
	PrevDayPx *string `json:"prevDayPx"`
}

// SpotMarketContexts indexes the context rows by their venue market identity.
type SpotMarketContexts map[string]*SpotAssetCtx

func IndexSpotMarketContexts(contexts []SpotAssetCtx) SpotMarketContexts {
	byMarket := make(SpotMarketContexts, len(contexts))
	for i := range contexts {
		coin := contexts[i].Coin
		if coin == "" {
			continue
		}
		if _, exists := byMarket[coin]; exists {
			byMarket[coin] = nil
			continue
		}
		byMarket[coin] = &contexts[i]
	}
	return byMarket
}

// Lookup matches a spot pair's Name to exactly one context's Coin.
func (c SpotMarketContexts) Lookup(market string) (*SpotAssetCtx, error) {
	ctx, ok := c[market]
	if !ok {
		return nil, fmt.Errorf("market %s has no spot context", market)
	}
	if ctx == nil {
		return nil, fmt.Errorf("market %s has duplicate spot contexts", market)
	}
	return ctx, nil
}

// LedgerDelta is the provider's union wire payload. Interpreting its effect on
// capital, fees or PnL belongs to the consuming application.
type LedgerDelta struct {
	Type        string `json:"type"`
	Usdc        string `json:"usdc"`
	UsdcValue   string `json:"usdcValue"`
	Fee         string `json:"fee"`
	User        string `json:"user"`
	Destination string `json:"destination"`
	Token       string `json:"token"`
	Amount      string `json:"amount"`
	Vault       string `json:"vault"`
	// Raw retains fields outside this compatibility view, including unknown
	// variants. DecodeLedgerDelta offers a typed view without PnL policy.
	Raw json.RawMessage `json:"-"`
}

// UnmarshalJSON accepts the venue's numeric and quoted decimal encodings while
// preserving this type's existing string fields and unknown delta payload.
func (d *LedgerDelta) UnmarshalJSON(data []byte) error {
	if d == nil {
		return fmt.Errorf("cannot unmarshal a ledger delta into a nil receiver")
	}
	var wire struct {
		Type        string          `json:"type"`
		Usdc        decimalWireText `json:"usdc"`
		UsdcValue   decimalWireText `json:"usdcValue"`
		Fee         decimalWireText `json:"fee"`
		User        string          `json:"user"`
		Destination string          `json:"destination"`
		Token       string          `json:"token"`
		Amount      decimalWireText `json:"amount"`
		Vault       string          `json:"vault"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*d = LedgerDelta{Type: wire.Type, Usdc: string(wire.Usdc), UsdcValue: string(wire.UsdcValue), Fee: string(wire.Fee), User: wire.User, Destination: wire.Destination, Token: wire.Token, Amount: string(wire.Amount), Vault: wire.Vault, Raw: bytes.Clone(data)}
	return nil
}

type LedgerUpdate struct {
	Delta LedgerDelta     `json:"delta"`
	Time  int64           `json:"time"`
	Hash  string          `json:"hash"`
	Raw   json.RawMessage `json:"-"`
}

// UnmarshalJSON preserves the original envelope without requiring an execution
// evidence hash, deduplicating rows or assigning a capital effect.
func (u *LedgerUpdate) UnmarshalJSON(data []byte) error {
	if u == nil {
		return fmt.Errorf("cannot unmarshal a ledger update into a nil receiver")
	}
	type wire LedgerUpdate
	var decoded wire
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	decoded.Raw = bytes.Clone(data)
	*u = LedgerUpdate(decoded)
	return nil
}
