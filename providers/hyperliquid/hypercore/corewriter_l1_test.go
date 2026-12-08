package hypercore

import (
	"encoding/json"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	hyperliquid "github.com/superform-xyz/superform-go-utils/providers/hyperliquid"
)

func TestMatchesL1Action(t *testing.T) {
	t.Parallel()

	agent := common.HexToAddress("0x0000000000000000000000000000000000000011")
	builder := common.HexToAddress("0x0000000000000000000000000000000000000022")
	destination := common.HexToAddress("0x0000000000000000000000000000000000000033")
	user := common.HexToAddress("0x0000000000000000000000000000000000000044")
	perp := uint32(0)

	tests := []struct {
		name     string
		action   CoreWriterAction
		match    hyperliquid.L1Action
		mismatch []hyperliquid.L1Action
	}{
		{
			name:     "USD class transfer",
			action:   USDClassTransferAction{Ntl: 25_500_000, ToPerp: true},
			match:    &hyperliquid.L1USDClassTransferAction{Ntl: 25_500_000, ToPerp: true},
			mismatch: []hyperliquid.L1Action{&hyperliquid.L1USDClassTransferAction{Ntl: 25_500_001, ToPerp: true}},
		},
		{
			name:   "API wallet",
			action: AddAPIWalletAction{Agent: agent, Name: "trading-agent"},
			match:  &hyperliquid.L1ApproveAgentAction{SignatureChainID: "0x0", AgentAddress: agent, AgentName: "trading-agent"},
			mismatch: []hyperliquid.L1Action{
				&hyperliquid.L1ApproveAgentAction{SignatureChainID: "0x0", AgentAddress: agent, AgentName: "other-agent"},
				// A user-signed approval of the same agent.
				&hyperliquid.L1ApproveAgentAction{SignatureChainID: "0xa4b1", AgentAddress: agent, AgentName: "trading-agent", Nonce: 1796751120404},
			},
		},
		{
			name:     "builder fee",
			action:   ApproveBuilderFeeAction{MaxFeeRate: 100, Builder: builder},
			match:    &hyperliquid.L1ApproveBuilderFeeAction{MaxFeeRate: 100, Builder: builder},
			mismatch: []hyperliquid.L1Action{&hyperliquid.L1ApproveBuilderFeeAction{MaxFeeRate: 101, Builder: builder}},
		},
		{
			name:   "send with null spot and subaccount",
			action: SendAssetAction{Destination: destination, SourceDex: DexSpotSentinel, DestinationDex: 0, Token: 7, Wei: 42},
			match:  &hyperliquid.L1SendAssetAction{Destination: destination, DestinationDexOrSpot: &perp, Token: 7, Wei: 42},
			mismatch: []hyperliquid.L1Action{
				&hyperliquid.L1SendAssetAction{Destination: destination, DestinationDexOrSpot: &perp, Token: 7, Wei: 43},
				&hyperliquid.L1SendAssetAction{Destination: destination, Token: 7, Wei: 42},
			},
		},
		{
			name:   "set abstraction",
			action: SetAbstractionAction{User: user, Mode: AbstractionUnifiedAccount},
			match:  &hyperliquid.L1UserSetAbstractionAction{SignatureChainID: "0x0", User: user, Abstraction: "u"},
			mismatch: []hyperliquid.L1Action{
				&hyperliquid.L1UserSetAbstractionAction{SignatureChainID: "0x0", User: user, Abstraction: "i"},
				&hyperliquid.L1UserSetAbstractionAction{SignatureChainID: "0x0", User: agent, Abstraction: "u"},
				&hyperliquid.L1UserSetAbstractionAction{SignatureChainID: "0xa4b1", User: user, Abstraction: "u", Nonce: 1},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.True(t, MatchesL1Action(tt.action, tt.match))
			for _, record := range tt.mismatch {
				require.False(t, MatchesL1Action(tt.action, record), "%+v", record)
			}
			require.False(t, MatchesL1Action(tt.action, hyperliquid.UnknownL1Action{Type: "noop"}))
		})
	}
	require.False(t, MatchesL1Action(SetAbstractionAction{User: user, Mode: 9}, &hyperliquid.L1UserSetAbstractionAction{SignatureChainID: "0x0", User: user}))
	require.False(t, MatchesL1Action(UnknownCoreWriterAction{ID: 1}, &hyperliquid.L1USDClassTransferAction{}))
}

// A mainnet mode change from CoreWriter action 16 (mode 1) and its explorer
// record, decoded end to end.
func TestSetAbstractionLiveFixture(t *testing.T) {
	t.Parallel()

	user := common.HexToAddress("0x41c46c328036fa7865d5cb15d531d7c5120f05c8")
	raw := append([]byte{CoreWriterEncodingVersion, 0, 0, byte(ActionSetAbstraction)},
		common.FromHex("00000000000000000000000041c46c328036fa7865d5cb15d531d7c5120f05c80000000000000000000000000000000000000000000000000000000000000001")...)
	action, err := DecodeCoreWriterAction(raw)
	require.NoError(t, err)
	require.Equal(t, SetAbstractionAction{User: user, Mode: AbstractionDisabled}, action)

	var record hyperliquid.L1Transaction
	require.NoError(t, json.Unmarshal([]byte(`{"time":1796751120404,"user":"0x41c46c328036fa7865d5cb15d531d7c5120f05c8","action":{"type":"userSetAbstraction","signatureChainId":"0x0","hyperliquidChain":"Mainnet","user":"0x41c46c328036fa7865d5cb15d531d7c5120f05c8","abstraction":"i","nonce":0},"block":1250338608,"hash":"0xeaf719d8df18a8b1ec70044a86a73001010031be7a1bc7838ebfc52b9e1c829c","error":null}`), &record))
	require.True(t, MatchesL1Action(action, record.Action))
}
