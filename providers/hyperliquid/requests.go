package hyperliquid

import (
	"strings"

	"github.com/ethereum/go-ethereum/common"
)

// InfoRequest is one /info request body. Build it with the constructors below and pass it to
// Post with the matching response type, or call the named InfoClient method. Applications that
// wrap Post with their own limiter and budget use the same constructors, so no caller assembles
// wire payloads by hand. Unset optional fields are omitted.
type InfoRequest struct {
	Type      string  `json:"type"`
	User      string  `json:"user,omitempty"`
	Builder   string  `json:"builder,omitempty"`
	Source    string  `json:"source,omitempty"`
	Dex       *string `json:"dex,omitempty"`
	OID       any     `json:"oid,omitempty"`
	StartTime *int64  `json:"startTime,omitempty"`
	EndTime   *int64  `json:"endTime,omitempty"`
}

// Info request types.
const (
	InfoClearinghouseState          = "clearinghouseState"
	InfoSpotClearinghouseState      = "spotClearinghouseState"
	InfoUserAbstraction             = "userAbstraction"
	InfoPreTransferCheck            = "preTransferCheck"
	InfoExtraAgents                 = "extraAgents"
	InfoUserRateLimit               = "userRateLimit"
	InfoMaxBuilderFee               = "maxBuilderFee"
	InfoOrderStatus                 = "orderStatus"
	InfoUserFills                   = "userFills"
	InfoUserFillsByTime             = "userFillsByTime"
	InfoUserNonFundingLedgerUpdates = "userNonFundingLedgerUpdates"
	InfoPerpMeta                    = "meta"
	InfoPerpMetaAndAssetCtxs        = "metaAndAssetCtxs"
	InfoPerpCategories              = "perpCategories"
	InfoSpotMeta                    = "spotMeta"
	InfoSpotMetaAndAssetCtxs        = "spotMetaAndAssetCtxs"
)

func wireAddress(address common.Address) string { return strings.ToLower(address.Hex()) }

func userRequest(kind string, user common.Address) InfoRequest {
	return InfoRequest{Type: kind, User: wireAddress(user)}
}

// ClearinghouseStateRequest reads perp account state on dex. The empty dex is the native perp
// exchange; builder-deployed exchanges use their registered name. Response: PerpState.
func ClearinghouseStateRequest(user common.Address, dex string) InfoRequest {
	r := userRequest(InfoClearinghouseState, user)
	r.Dex = &dex
	return r
}

// SpotClearinghouseStateRequest reads spot balances. Response: SpotState or
// SpotStateWithMaintenance.
func SpotClearinghouseStateRequest(user common.Address) InfoRequest {
	return userRequest(InfoSpotClearinghouseState, user)
}

// UserAbstractionRequest reads the account mode. Response: string.
func UserAbstractionRequest(user common.Address) InfoRequest {
	return userRequest(InfoUserAbstraction, user)
}

// PreTransferCheckRequest reads the fee and sanctions status for a transfer from source to
// recipient. Response: TransferCheck.
func PreTransferCheckRequest(source, recipient common.Address) InfoRequest {
	r := userRequest(InfoPreTransferCheck, recipient)
	r.Source = wireAddress(source)
	return r
}

// ExtraAgentsRequest reads enrolled agents. Response: []ExtraAgent or []RawExtraAgent.
func ExtraAgentsRequest(user common.Address) InfoRequest {
	return userRequest(InfoExtraAgents, user)
}

// UserRateLimitRequest reads the address's cumulative request allowance. Response: UserRateLimit.
func UserRateLimitRequest(user common.Address) InfoRequest {
	return userRequest(InfoUserRateLimit, user)
}

// MaxBuilderFeeRequest reads the maximum fee the user has approved for builder.
func MaxBuilderFeeRequest(user, builder common.Address) InfoRequest {
	r := userRequest(InfoMaxBuilderFee, user)
	r.Builder = wireAddress(builder)
	return r
}

// OrderStatusRequest reads one order by numeric order ID or client order ID string.
// Response: OrderStatusResponse.
func OrderStatusRequest(user common.Address, oid any) InfoRequest {
	r := userRequest(InfoOrderStatus, user)
	r.OID = oid
	return r
}

// UserFillsRequest reads the account's most recent unaggregated fills.
func UserFillsRequest(user common.Address) InfoRequest {
	return userRequest(InfoUserFills, user)
}

// UserFillsByTimeRequest reads one page of unaggregated fills in the inclusive time range.
func UserFillsByTimeRequest(user common.Address, startTime int64, endTime *int64) InfoRequest {
	r := userRequest(InfoUserFillsByTime, user)
	r.StartTime, r.EndTime = &startTime, endTime
	return r
}

// NonFundingLedgerUpdatesRequest reads one page from startTime, optionally ending at endTime.
// Response: []LedgerUpdate.
func NonFundingLedgerUpdatesRequest(user common.Address, startTime int64, endTime *int64) InfoRequest {
	r := userRequest(InfoUserNonFundingLedgerUpdates, user)
	r.StartTime, r.EndTime = &startTime, endTime
	return r
}

// PerpMetaRequest reads native perp market metadata. Response: PerpMeta.
func PerpMetaRequest() InfoRequest { return InfoRequest{Type: InfoPerpMeta} }

// PerpMetaAndAssetCtxsRequest reads dex's perp markets with their live contexts. The empty dex is
// the native perp exchange. Response: a two-element array for DecodePerpMetaAndAssetCtxs.
func PerpMetaAndAssetCtxsRequest(dex string) InfoRequest {
	return InfoRequest{Type: InfoPerpMetaAndAssetCtxs, Dex: &dex}
}

// PerpCategoriesRequest reads every perp market's published category across all exchanges.
// Response: []PerpCategory.
func PerpCategoriesRequest() InfoRequest { return InfoRequest{Type: InfoPerpCategories} }

// SpotMetaRequest reads spot tokens and markets. Response: SpotMeta.
func SpotMetaRequest() InfoRequest { return InfoRequest{Type: InfoSpotMeta} }

// SpotMetaAndAssetCtxsRequest reads spot markets with their live contexts. Response: a
// two-element array for DecodeSpotMetaAndAssetCtxs.
func SpotMetaAndAssetCtxsRequest() InfoRequest { return InfoRequest{Type: InfoSpotMetaAndAssetCtxs} }
