package bundlerevents

import (
	"encoding/json"
	"io"
)

// Transaction is Bundler's public Explorer transaction: the body of
// GET /explorer/transactions/{transaction_id}. Fields, JSON tags, field order
// and nil-versus-empty semantics mirror Bundler's generated swagger model
// (services/rest-api-svc/swaggergen/models/explorer_transaction.go), so
// WriteJSON produces Bundler's exact bytes.
type Transaction struct {
	Actions                    []string           `json:"actions"`
	ChainTransactions          []ChainTransaction `json:"chain_transactions"`
	Destinations               []TokenEntry       `json:"destinations"`
	Errors                     []string           `json:"errors"`
	EstimatedRecoveredBalances []TokenEntry       `json:"estimated_recovered_balances"`
	FeeBreakdown               *FeeBreakdown      `json:"fee_breakdown"`
	ProtocolActions            []ProtocolAction   `json:"protocol_actions,omitempty"`
	Sources                    []TokenEntry       `json:"sources"`
	Status                     string             `json:"status"`
	Timestamp                  uint64             `json:"timestamp"`
	TransactionID              string             `json:"transaction_id"`
	UserAddress                string             `json:"user_address,omitempty"`
}

// Summary is the list view of a transaction: the detail without protocol actions.
func (t Transaction) Summary() Transaction {
	t.ProtocolActions = nil
	return t
}

// ChainTransaction is one chain's execution of a transaction.
type ChainTransaction struct {
	ChainID       uint64  `json:"chain_id"`
	ExecutionType string  `json:"execution_type,omitempty"`
	Hash          *string `json:"hash"`
	Status        string  `json:"status,omitempty"`
}

// TokenEntry is a token moved, received or recovered by a transaction.
type TokenEntry struct {
	Address   string  `json:"address"`
	Amount    string  `json:"amount,omitempty"`
	AmountUsd float64 `json:"amount_usd,omitempty"`
	ChainID   uint64  `json:"chain_id"`
	Logo      string  `json:"logo,omitempty"`
	Name      string  `json:"name,omitempty"`
	Price     float64 `json:"price,omitempty"`
	Symbol    string  `json:"symbol,omitempty"`
	Type      string  `json:"type,omitempty"`
}

// FeeBreakdown separates Superform's fees from external ones.
type FeeBreakdown struct {
	ExternalFees  map[string]float64 `json:"external_fees"`
	SuperformFees []Fee              `json:"superform_fees"`
}

// Fee is one Superform fee.
type Fee struct {
	AmountUsd  string `json:"amount_usd,omitempty"`
	Percentage string `json:"percentage,omitempty"`
	Type       string `json:"type,omitempty"`
}

// ProtocolAction is protocol-specific work found while reconciling execution receipts.
type ProtocolAction struct {
	ChainID            uint64                   `json:"chain_id,omitempty"`
	EvmLogIndex        uint64                   `json:"evm_log_index,omitempty"`
	EvmTransactionHash string                   `json:"evm_transaction_hash,omitempty"`
	ExecutionID        string                   `json:"execution_id,omitempty"`
	HookID             string                   `json:"hook_id,omitempty"`
	Hypercore          *HypercoreProtocolAction `json:"hypercore,omitempty"`
	ID                 string                   `json:"id,omitempty"`
	OccurrenceID       string                   `json:"occurrence_id,omitempty"`
	Status             string                   `json:"status,omitempty"`
}

// HypercoreProtocolAction is a CoreWriter action applied on HyperCore.
type HypercoreProtocolAction struct {
	Account            string `json:"account,omitempty"`
	CorewriterActionID uint32 `json:"corewriter_action_id,omitempty"`
	Kind               string `json:"kind,omitempty"`
	TransactionHash    string `json:"transaction_hash,omitempty"`
}

// ListResponse is the body of GET /explorer/transactions.
type ListResponse struct {
	TotalCount   uint64        `json:"total_count,omitempty"`
	TotalPages   uint64        `json:"total_pages,omitempty"`
	Transactions []Transaction `json:"transactions"`
}

// DetailResponse is the body of GET /explorer/transactions/{transaction_id}.
type DetailResponse struct {
	Transaction *Transaction `json:"transaction,omitempty"`
}

// WriteJSON encodes v as Bundler's REST API does (go-openapi JSONProducer):
// no HTML escaping and a trailing newline.
func WriteJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// Public field values Bundler emits today. Producers reject others; consumers
// accept unknown values so that additive Bundler changes never poison them.
var (
	transactionStatuses    = set("pending", "completed", "error")
	transactionActions     = set("unknown", "migrate", "deposit", "withdraw", "stake", "unstake", "claim", "swap", "send")
	protocolActionStatuses = set("submitted", "confirmed", "failed")
	hypercoreActionKinds   = set("deposit", "usd_class_transfer", "api_wallet_approval", "builder_fee_approval", "asset_send", "unknown", "set_abstraction")
)

func set(values ...string) map[string]struct{} {
	m := make(map[string]struct{}, len(values))
	for _, v := range values {
		m[v] = struct{}{}
	}
	return m
}
