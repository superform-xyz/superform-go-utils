package bundlerevents

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// Marshal is the producer gate: it validates the whole snapshot, including
// the public body's enum values, and encodes it deterministically.
func Marshal(s *TransactionSnapshot) ([]byte, error) {
	if err := validateEnvelope(s); err != nil {
		return nil, err
	}
	if err := validatePublic(&s.Transaction); err != nil {
		return nil, err
	}
	if s.Submission != nil {
		if err := s.Submission.Validate(); err != nil {
			return nil, fmt.Errorf("submission: %w", err)
		}
	}
	previous := ""
	for i, e := range s.Executions {
		if err := e.Validate(); err != nil {
			return nil, fmt.Errorf("execution %d: %w", i, err)
		}
		id := e.ObservationID()
		if id <= previous {
			return nil, errors.New("executions must be unique and ordered by observation ID")
		}
		previous = id
	}
	if _, err := s.ProtocolContext(); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := WriteJSON(&buf, s); err != nil {
		return nil, fmt.Errorf("encode transaction snapshot: %w", err)
	}
	payload := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	if len(payload) > maxPayloadBytes {
		return nil, errors.New("transaction snapshot exceeds size limit")
	}
	return payload, nil
}

// Unmarshal is the consumer gate: it decodes a message and checks only the
// snapshot's identity. Consumers validate the sections they use with
// Submission.Validate and Execution.Validate, and treat the public body as
// opaque, so additive Bundler changes never poison them.
func Unmarshal(subject string, data []byte) (*TransactionSnapshot, error) {
	if len(data) == 0 || len(data) > MaxMessageBytes {
		return nil, errors.New("invalid transaction snapshot size")
	}
	var s TransactionSnapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("decode transaction snapshot: %w", err)
	}
	if err := validateEnvelope(&s); err != nil {
		return nil, err
	}
	if subject != Subject(s.TransactionID) {
		return nil, errors.New("transaction snapshot does not belong to its subject")
	}
	return &s, nil
}

func validateEnvelope(s *TransactionSnapshot) error {
	switch {
	case s == nil:
		return errors.New("missing transaction snapshot")
	case !nonZeroHex(s.TransactionID, 32):
		return errors.New("transaction ID must be a nonzero lowercase 32-byte hex string")
	case s.Revision == 0:
		return errors.New("revision must be positive")
	case s.CreatedAt.IsZero():
		return errors.New("created_at is required")
	case !strings.EqualFold(s.Transaction.TransactionID, s.TransactionID):
		return errors.New("public transaction ID does not match the snapshot")
	}
	return nil
}

// Public field values Bundler emits today. Producers reject others; consumers
// accept unknown values so that additive Bundler changes never poison them.
var (
	transactionStatuses    = []string{"pending", "completed", "error"}
	transactionActions     = []string{"unknown", "migrate", "deposit", "withdraw", "stake", "unstake", "claim", "swap", "send"}
	protocolActionStatuses = []string{"submitted", "confirmed", "failed"}
	hypercoreActionKinds   = []string{"deposit", "usd_class_transfer", "api_wallet_approval", "builder_fee_approval", "asset_send", "unknown", "set_abstraction"}
)

func validatePublic(t *Transaction) error {
	if !slices.Contains(transactionStatuses, t.Status) {
		return fmt.Errorf("unknown transaction status %q", t.Status)
	}
	for _, action := range t.Actions {
		if !slices.Contains(transactionActions, action) {
			return fmt.Errorf("unknown transaction action %q", action)
		}
	}
	if t.FeeBreakdown == nil {
		return errors.New("fee breakdown is required")
	}
	for _, action := range t.ProtocolActions {
		if !slices.Contains(protocolActionStatuses, action.Status) {
			return fmt.Errorf("unknown protocol action status %q", action.Status)
		}
		if h := action.Hypercore; h != nil {
			if !slices.Contains(hypercoreActionKinds, h.Kind) {
				return fmt.Errorf("unknown HyperCore action kind %q", h.Kind)
			}
		}
	}
	return nil
}

// Validate checks the submission facts a wallet watch relies on.
func (s *Submission) Validate() error {
	if !nonZeroHex(s.Account, 20) {
		return errors.New("account must be a nonzero lowercase 20-byte hex string")
	}
	if s.SubmittedAt.IsZero() || s.ExpiresAt.Before(s.SubmittedAt.Truncate(time.Second)) {
		return errors.New("expiry must not precede submission")
	}
	for _, token := range s.ExpectedTokenIns {
		if token.ChainID == 0 || !lowerHex(token.TokenAddress, 20) || !digits(token.Amount) {
			return errors.New("invalid expected token")
		}
	}
	return nil
}

// Validate checks reference syntax, never blockchain truth.
func (e Execution) Validate() error {
	if e.ChainID == 0 || e.ChainID > math.MaxInt64 {
		return errors.New("invalid execution chain")
	}
	if !nonZeroHex(e.TransactionHash, 32) || !nonZeroHex(e.Sender, 20) {
		return errors.New("invalid execution address or hash")
	}
	if !identity(e.IntentID) || !identity(e.ExecutionID) {
		return errors.New("invalid execution identity")
	}
	switch e.Kind {
	case ExecutionKindUserOp:
		if e.Destination != nil {
			return errors.New("source execution must not assert a destination message")
		}
	case ExecutionKindDestination:
		d := e.Destination
		if d == nil || d.OriginChainID == 0 || d.OriginChainID > math.MaxInt64 ||
			!identity(d.BridgeProvider) || !identity(d.ProviderMessageID) {
			return errors.New("invalid destination message identity")
		}
	default:
		return fmt.Errorf("unknown execution kind %q", e.Kind)
	}
	return nil
}

// nonZeroHex requires an exactly sized, lowercase, nonzero 0x hex string.
func nonZeroHex(value string, size int) bool {
	return lowerHex(value, size) && strings.Trim(value[2:], "0") != ""
}

// lowerHex requires an exactly sized, lowercase 0x hex string.
func lowerHex(value string, size int) bool {
	return len(value) == 2+size*2 && strings.HasPrefix(value, "0x") && strings.Trim(value[2:], "0123456789abcdef") == ""
}

// identity requires 1-256 printable ASCII characters without spaces.
func identity(value string) bool {
	if len(value) == 0 || len(value) > 256 {
		return false
	}
	for _, b := range []byte(value) {
		if b < '!' || b > '~' {
			return false
		}
	}
	return true
}

func digits(value string) bool {
	return value != "" && strings.Trim(value, "0123456789") == ""
}
