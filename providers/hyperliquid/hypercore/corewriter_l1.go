package hypercore

import (
	"github.com/ethereum/go-ethereum/common"

	hyperliquid "github.com/superform-xyz/superform-go-utils/providers/hyperliquid"
)

// coreWriterSignatureChainID marks explorer records of CoreWriter actions that
// reuse a user-signed action type. Such records also have nonce 0.
const coreWriterSignatureChainID = "0x0"

// MatchesL1Action reports whether an L1 Explorer record carries exactly the
// payload of a CoreWriter action. The explorer writes a zero subaccount and the
// spot DEX sentinel as null. Both the enqueue and the applied record match; a
// match says nothing about whether HyperCore applied the action.
func MatchesL1Action(action CoreWriterAction, record hyperliquid.L1Action) bool {
	switch want := action.(type) {
	case USDClassTransferAction:
		got, ok := record.(*hyperliquid.L1USDClassTransferAction)
		return ok && got.Ntl == want.Ntl && got.ToPerp == want.ToPerp
	case AddAPIWalletAction:
		got, ok := record.(*hyperliquid.L1ApproveAgentAction)
		return ok && got.SignatureChainID == coreWriterSignatureChainID && got.Nonce == 0 &&
			got.AgentAddress == want.Agent && got.AgentName == want.Name
	case ApproveBuilderFeeAction:
		got, ok := record.(*hyperliquid.L1ApproveBuilderFeeAction)
		return ok && got.MaxFeeRate == want.MaxFeeRate && got.Builder == want.Builder
	case SendAssetAction:
		got, ok := record.(*hyperliquid.L1SendAssetAction)
		return ok && got.Destination == want.Destination && zeroIfNil(got.FromSubAccount) == want.Subaccount &&
			spotIfNil(got.SourceDexOrSpot) == want.SourceDex && spotIfNil(got.DestinationDexOrSpot) == want.DestinationDex &&
			got.Token == want.Token && got.Wei == want.Wei
	case SetAbstractionAction:
		got, ok := record.(*hyperliquid.L1UserSetAbstractionAction)
		code := abstractionCode(want.Mode)
		return ok && code != "" && got.SignatureChainID == coreWriterSignatureChainID && got.Nonce == 0 &&
			got.User == want.User && got.Abstraction == code
	default:
		return false
	}
}

// abstractionCode is the explorer's short code for a CoreWriter account mode.
func abstractionCode(mode uint8) string {
	switch mode {
	case AbstractionDisabled:
		return "i"
	case AbstractionUnifiedAccount:
		return "u"
	case AbstractionPortfolioMargin:
		return "p"
	default:
		return ""
	}
}

func zeroIfNil(address *common.Address) common.Address {
	if address == nil {
		return common.Address{}
	}
	return *address
}

func spotIfNil(dex *uint32) uint32 {
	if dex == nil {
		return DexSpotSentinel
	}
	return *dex
}
