package bundlerevents

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
)

const (
	OwnerBundler    = "bundler"
	OwnerPersephone = "persephone"
)

// Hook identifies one occurrence in the original request order. Deliberately
// exclude calldata, signatures and hook parameters from the broker contract.
type Hook struct {
	Position     uint32        `json:"position"`
	ChainID      uint64        `json:"chain_id"`
	HookID       string        `json:"hook_id"`
	OccurrenceID string        `json:"occurrence_id"`
	ActionType   uint32        `json:"action_type"`
	ExecutionID  string        `json:"execution_id"`
	Kind         ExecutionKind `json:"kind"`
}

// ExecutionSelection points to one successful attempt in the cumulative
// execution ledger. UserOpHash is the EntryPoint hash of the submitted op.
type ExecutionSelection struct {
	ChainID       uint64        `json:"chain_id"`
	Kind          ExecutionKind `json:"kind"`
	ExecutionID   string        `json:"execution_id"`
	ObservationID string        `json:"observation_id"`
	UserOpHash    string        `json:"userop_hash,omitempty"`
}

// ProtocolContext is private to the consumers of execution settlement. Owner
// is chosen on first submission, even if a late build fills the plan afterwards.
type ProtocolContext struct {
	Version         int                  `json:"version"`
	Generation      string               `json:"generation"`
	Owner           string               `json:"owner"`
	Ready           bool                 `json:"ready"`
	Hooks           []Hook               `json:"hooks"`
	Selections      []ExecutionSelection `json:"selections"`
	ExecutionStatus string               `json:"execution_status"`
	ExecutionErrors []string             `json:"execution_errors"`
}

func (s *TransactionSnapshot) SetProtocolContext(p ProtocolContext) error {
	p.Version = 1
	p.Selections = slices.Clone(p.Selections)
	slices.SortFunc(p.Selections, func(a, b ExecutionSelection) int { return cmp.Compare(a.ObservationID, b.ObservationID) })
	if err := p.validate(s); err != nil {
		return err
	}
	p.Generation = p.generation(s)
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	s.Protocol = data
	return nil
}

// ProtocolContext returns nil for older publishers. Malformed or unsupported
// metadata is distinct from a missing extension or a pending build.
func (s *TransactionSnapshot) ProtocolContext() (*ProtocolContext, error) {
	if len(s.Protocol) == 0 {
		return nil, nil
	}
	var p ProtocolContext
	if err := json.Unmarshal(s.Protocol, &p); err != nil {
		return nil, fmt.Errorf("decode protocol context: %w", err)
	}
	if err := p.validate(s); err != nil {
		return nil, err
	}
	if p.Generation != p.generation(s) {
		return nil, errors.New("protocol generation does not match plan and selected attempts")
	}
	return &p, nil
}

// Bind only immutable inputs to a proof. Status updates, error text, older
// attempts and Bundler's independent verdict must not invalidate a receipt.
func (p ProtocolContext) generation(s *TransactionSnapshot) string {
	inputs := struct {
		Intent, Sender string
		Ready          bool
		Hooks          []Hook
		Selections     []ExecutionSelection
	}{s.TransactionID, strings.ToLower(s.Transaction.UserAddress), p.Ready, p.Hooks, p.Selections}
	if len(inputs.Selections) == 0 {
		inputs.Selections = nil
	}
	data, _ := json.Marshal(inputs) // only strings, booleans, integers and slices thereof
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type executionKey struct {
	chain uint64
	kind  ExecutionKind
	id    string
}

func (p ProtocolContext) validate(s *TransactionSnapshot) error {
	if p.Version != 1 || !slices.Contains(transactionStatuses, p.ExecutionStatus) {
		return errors.New("unsupported protocol version or execution status")
	}
	switch p.Owner {
	case OwnerBundler, OwnerPersephone:
	default:
		return errors.New("invalid protocol owner")
	}
	if !p.Ready {
		if p.Owner != OwnerBundler || len(p.Hooks) != 0 || len(p.Selections) != 0 {
			return errors.New("incomplete build must retain Bundler ownership without plan or selections")
		}
		return nil
	}
	sender := strings.ToLower(s.Transaction.UserAddress)
	if len(p.Hooks) == 0 || !nonZeroHex(sender, 20) {
		return errors.New("ready protocol plan requires hooks and account")
	}
	for i, h := range p.Hooks {
		if uint64(h.Position) != uint64(i) || h.ChainID == 0 || h.ChainID > math.MaxInt64 || !identity(h.HookID) || !identity(h.ExecutionID) ||
			(h.Kind != ExecutionKindUserOp && h.Kind != ExecutionKindDestination) || h.OccurrenceID != fmt.Sprintf("%d:%d:%s", h.ChainID, i, h.HookID) {
			return fmt.Errorf("invalid hook occurrence at position %d", i)
		}
	}
	refs := make(map[string]Execution, len(s.Executions))
	for _, e := range s.Executions {
		refs[e.ObservationID()] = e
	}
	seen := make(map[executionKey]bool, len(p.Selections))
	prior := ""
	for _, sel := range p.Selections {
		e, ok := refs[sel.ObservationID]
		key := executionKey{sel.ChainID, sel.Kind, sel.ExecutionID}
		if !ok || e.Validate() != nil || sel.ObservationID <= prior || seen[key] ||
			!strings.EqualFold(e.IntentID, s.TransactionID) || e.Sender != sender || e.Kind != sel.Kind || e.ChainID != sel.ChainID || e.ExecutionID != sel.ExecutionID ||
			(sel.UserOpHash != "" && (sel.Kind != ExecutionKindUserOp || !nonZeroHex(sel.UserOpHash, 32))) {
			return errors.New("invalid or conflicting execution selection")
		}
		seen[key] = true
		prior = sel.ObservationID
	}
	return nil
}
