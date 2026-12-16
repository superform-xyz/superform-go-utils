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

const protocolVersion = 2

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

// PlannedRoute describes an execution before any receipt exists. Several
// bridge legs can share a destination execution. An unknown provider is empty.
type PlannedRoute struct {
	ChainID        uint64        `json:"chain_id"`
	Kind           ExecutionKind `json:"kind"`
	ExecutionID    string        `json:"execution_id"`
	BridgeProvider string        `json:"bridge_provider,omitempty"`
}

func compareRoutes(a, b PlannedRoute) int {
	return cmp.Or(cmp.Compare(a.ChainID, b.ChainID), cmp.Compare(a.Kind, b.Kind),
		cmp.Compare(a.ExecutionID, b.ExecutionID), cmp.Compare(a.BridgeProvider, b.BridgeProvider))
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

// ProtocolContext carries build and execution facts once the plan is available.
// Consumers decide which protocols apply.
type ProtocolContext struct {
	Version         int                  `json:"version"`
	Generation      string               `json:"generation"`
	Hooks           []Hook               `json:"hooks"`
	Routes          []PlannedRoute       `json:"routes"`
	Selections      []ExecutionSelection `json:"selections"`
	ExecutionStatus string               `json:"execution_status"`
	ExecutionErrors []string             `json:"execution_errors"`
}

// SetProtocolContext attaches a complete plan with stable route and attempt ordering.
func (s *TransactionSnapshot) SetProtocolContext(p ProtocolContext) error {
	p.Version = protocolVersion
	p.Routes = slices.Clone(p.Routes)
	slices.SortFunc(p.Routes, compareRoutes)
	p.Routes = slices.Compact(p.Routes)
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

// ProtocolContext returns nil for snapshots without a complete plan.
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
		Hooks          []Hook
		Routes         []PlannedRoute
		Selections     []ExecutionSelection
	}{s.TransactionID, strings.ToLower(s.Transaction.UserAddress), p.Hooks, p.Routes, p.Selections}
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
	if p.Version != protocolVersion || !slices.Contains(transactionStatuses, p.ExecutionStatus) {
		return errors.New("unsupported protocol version or execution status")
	}
	sender := strings.ToLower(s.Transaction.UserAddress)
	if len(p.Hooks) == 0 || !nonZeroHex(sender, 20) {
		return errors.New("protocol plan requires hooks and account")
	}
	routes := make(map[executionKey]map[string]bool, len(p.Routes))
	for i, route := range p.Routes {
		if route.ChainID == 0 || route.ChainID > math.MaxInt64 || !identity(route.ExecutionID) ||
			(route.Kind != ExecutionKindUserOp && route.Kind != ExecutionKindDestination) ||
			(route.BridgeProvider != "" && (route.Kind != ExecutionKindDestination || !identity(route.BridgeProvider))) ||
			(i > 0 && compareRoutes(p.Routes[i-1], route) >= 0) {
			return fmt.Errorf("invalid planned route at position %d", i)
		}
		key := executionKey{route.ChainID, route.Kind, route.ExecutionID}
		if routes[key] == nil {
			routes[key] = make(map[string]bool)
		}
		routes[key][route.BridgeProvider] = true
	}
	for i, h := range p.Hooks {
		if uint64(h.Position) != uint64(i) || !identity(h.HookID) || routes[executionKey{h.ChainID, h.Kind, h.ExecutionID}] == nil ||
			h.OccurrenceID != fmt.Sprintf("%d:%d:%s", h.ChainID, i, h.HookID) {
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
		var provider string
		if e.Destination != nil {
			provider = e.Destination.BridgeProvider
		}
		if !ok || e.Validate() != nil || sel.ObservationID <= prior || seen[key] || !routes[key][provider] ||
			!strings.EqualFold(e.IntentID, s.TransactionID) || e.Sender != sender || e.Kind != sel.Kind || e.ChainID != sel.ChainID || e.ExecutionID != sel.ExecutionID ||
			(sel.UserOpHash != "" && (sel.Kind != ExecutionKindUserOp || !nonZeroHex(sel.UserOpHash, 32))) {
			return errors.New("invalid or conflicting execution selection")
		}
		seen[key] = true
		prior = sel.ObservationID
	}
	return nil
}
