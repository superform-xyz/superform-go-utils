// Package bundlerevents is the contract of BUNDLER_TRANSACTIONS_V1, the one
// stream through which Bundler feeds Persephone its transactions.
//
// Bundler publishes the full current snapshot of every submitted transaction
// whenever it changes, on one subject per transaction. The stream keeps only
// each subject's latest message, so a consumer that reads it from the start
// sees the latest snapshot of every transaction. Consumers upsert by
// Revision and never derive state from the snapshot's public body.
//
// The contract evolves additively: new fields and enum values may appear in
// v1, and consumers must tolerate them. A breaking change needs a new
// subject version.
package bundlerevents

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/superform-xyz/superform-go-utils/pkg/jetstream"
)

const (
	StreamName      = "BUNDLER_TRANSACTIONS_V1"
	SubjectPrefix   = "bundler.transactions.v1."
	SubjectFilter   = SubjectPrefix + ">"
	MaxMessageBytes = 1 << 20
	// maxPayloadBytes leaves room for the publish headers, which the stream
	// counts against MaxMessageBytes together with the payload.
	maxPayloadBytes = MaxMessageBytes - 4<<10
)

// TransactionsStream is the provisioned stream every publisher and consumer checks.
var TransactionsStream = jetstream.StreamContract{
	Name:              StreamName,
	Subjects:          []string{SubjectFilter},
	MaxMsgSize:        MaxMessageBytes,
	MaxMsgsPerSubject: 1,
	Duplicates:        10 * time.Minute,
}

// Subject is the subject that carries a transaction's snapshots.
func Subject(transactionID string) string {
	return SubjectPrefix + strings.ToLower(transactionID)
}

// MessageID identifies one revision of a transaction's snapshot.
func MessageID(transactionID string, revision uint64) string {
	return strings.ToLower(transactionID) + ":" + strconv.FormatUint(revision, 10)
}

// TransactionSnapshot is everything Persephone receives about a submitted transaction.
type TransactionSnapshot struct {
	// TransactionID is the lowercase intent root.
	TransactionID string `json:"transaction_id"`
	// Revision starts at 1 and grows by one with every published change.
	Revision uint64 `json:"revision"`
	// CreatedAt orders and filters list reads at full precision.
	CreatedAt time.Time `json:"created_at"`
	// Transaction is the public body, exactly as Bundler serves it.
	Transaction Transaction `json:"transaction"`
	// Submission is set once the intent is queued for execution with the
	// facts a wallet watch needs.
	Submission *Submission `json:"submission,omitempty"`
	// Executions are every transaction reference Bundler observed for the
	// intent, ordered by ObservationID. The list only grows.
	Executions []Execution `json:"executions"`
	// Decode this extension separately so other consumers can ignore future versions.
	Protocol json.RawMessage `json:"protocol_context,omitempty"`
}

// Submission is when and with what an intent was queued for execution.
type Submission struct {
	Account          string        `json:"account"`
	SubmittedAt      time.Time     `json:"submitted_at"`
	ExpiresAt        time.Time     `json:"expires_at"`
	ExpectedTokenIns []TokenAmount `json:"expected_token_ins"`
}

// TokenAmount is a raw base-unit amount of a token on a chain.
type TokenAmount struct {
	ChainID      uint64 `json:"chain_id"`
	TokenAddress string `json:"token_address"`
	Amount       string `json:"amount"`
}

// ExecutionKind says which side of an intent a transaction executed.
type ExecutionKind string

const (
	// ExecutionKindUserOp is a source transaction; it may carry several UserOps.
	ExecutionKindUserOp ExecutionKind = "userop"
	// ExecutionKindDestination is a destination application attempt.
	ExecutionKindDestination ExecutionKind = "destination"
)

// Execution references a transaction Bundler observed. It asserts neither
// inclusion, success nor collected fees: consumers verify chain evidence.
type Execution struct {
	Kind            ExecutionKind `json:"kind"`
	IntentID        string        `json:"intent_id"`
	ExecutionID     string        `json:"execution_id"`
	ChainID         uint64        `json:"chain_id"`
	TransactionHash string        `json:"transaction_hash"`
	// Sender is the expected executing smart account.
	Sender string `json:"sender"`
	// Destination identifies the provider message of a destination attempt.
	Destination *DestinationContext `json:"destination,omitempty"`
}

// DestinationContext identifies the provider message whose application
// transaction was observed. Across deposit IDs are scoped by origin chain.
type DestinationContext struct {
	BridgeProvider    string `json:"bridge_provider"`
	OriginChainID     uint64 `json:"origin_chain_id"`
	ProviderMessageID string `json:"provider_message_id"`
}

// ObservationID is stable across revisions and equals the event ID of
// Bundler's former ExecutionObserved message for the same reference.
func (e Execution) ObservationID() string {
	var provider, origin, message string
	origin = "0"
	if d := e.Destination; d != nil {
		provider, origin, message = d.BridgeProvider, strconv.FormatUint(d.OriginChainID, 10), d.ProviderMessageID
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{
		"bundler-observed-v1", strconv.FormatInt(e.Kind.number(), 10),
		e.IntentID, e.ExecutionID, strconv.FormatUint(e.ChainID, 10),
		e.TransactionHash, e.Sender, provider, origin, message,
	}, "\n")))
	return hex.EncodeToString(sum[:])
}

// number is the kind's value in Bundler's former observation contract.
func (k ExecutionKind) number() int64 {
	switch k {
	case ExecutionKindUserOp:
		return 1
	case ExecutionKindDestination:
		return 2
	default:
		return 0
	}
}
