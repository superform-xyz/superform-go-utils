package bundlerevents

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProtocolLatestSnapshot(t *testing.T) {
	s := fixtures()["same_chain_deposit"]
	e := userOp()
	s.Transaction.UserAddress = e.Sender
	p, err := s.ProtocolContext()
	require.NoError(t, err)
	require.Nil(t, p)
	p = &ProtocolContext{ExecutionStatus: "pending"}
	require.Error(t, s.SetProtocolContext(*p))
	p.Routes = []PlannedRoute{{ChainID: e.ChainID, Kind: e.Kind, ExecutionID: e.ExecutionID}}
	for i := range 11 {
		h := Hook{Position: uint32(i), ChainID: 8453, HookID: "hook", OccurrenceID: fmt.Sprintf("8453:%d:hook", i), ExecutionID: e.ExecutionID, Kind: e.Kind, ActionType: 1}
		if i == 2 || i == 10 {
			h.ActionType = 28
		}
		p.Hooks = append(p.Hooks, h)
	}
	require.NoError(t, s.SetProtocolContext(*p))
	plan, err := s.ProtocolContext()
	require.NoError(t, err)
	p.Selections = []ExecutionSelection{{ChainID: e.ChainID, Kind: e.Kind, ExecutionID: e.ExecutionID, ObservationID: e.ObservationID(), UserOpHash: sourceHash}}
	require.NoError(t, s.SetProtocolContext(*p))
	data, err := Marshal(s)
	require.NoError(t, err)
	latest, err := Unmarshal(Subject(intentID), data)
	require.NoError(t, err)
	got, err := latest.ProtocolContext()
	require.NoError(t, err)
	require.NotEqual(t, plan.Generation, got.Generation)
	require.Equal(t, p.Hooks, got.Hooks)
	require.Equal(t, p.Routes, got.Routes)
	require.NotContains(t, string(latest.Protocol), `"owner"`)
	require.NotContains(t, string(latest.Protocol), `"ready"`)
	require.Equal(t, e.ObservationID(), latest.Executions[0].ObservationID())
	require.Equal(t, s.Transaction, latest.Transaction)
	s.Revision++
	p.ExecutionStatus = "completed"
	require.NoError(t, s.SetProtocolContext(*p))
	updated, err := s.ProtocolContext()
	require.NoError(t, err)
	require.Equal(t, got.Generation, updated.Generation)
	p.Hooks[0].Position = 1
	require.Error(t, s.SetProtocolContext(*p))
	p.Hooks[0].Position = 0
	p.Selections = append(p.Selections, p.Selections[0])
	require.Error(t, s.SetProtocolContext(*p))
	p.Selections = p.Selections[:1]
	p.Selections[0].ObservationID = destination().ObservationID()
	require.Error(t, s.SetProtocolContext(*p))
	p.Selections = nil
	p.ExecutionErrors = []string{strings.Repeat("x", MaxMessageBytes)}
	require.NoError(t, s.SetProtocolContext(*p))
	_, err = Marshal(s)
	require.ErrorContains(t, err, "size limit")
}

func TestPlannedRoutesBeforeAndAfterExecution(t *testing.T) {
	s := fixtures()["same_chain_deposit"]
	src, dst := userOp(), destination()
	s.Transaction.UserAddress = src.Sender
	s.Executions = nil
	source := PlannedRoute{Kind: src.Kind, ExecutionID: src.ExecutionID, ChainID: src.ChainID}
	target := PlannedRoute{Kind: dst.Kind, ExecutionID: dst.ExecutionID, ChainID: dst.ChainID, BridgeProvider: "across"}
	p := ProtocolContext{
		ExecutionStatus: "pending",
		Hooks:           []Hook{{Kind: dst.Kind, ExecutionID: dst.ExecutionID, ChainID: dst.ChainID, HookID: "deposit", OccurrenceID: "42161:0:deposit"}},
		Routes:          []PlannedRoute{target, source, target},
	}
	require.NoError(t, s.SetProtocolContext(p))
	first, err := s.ProtocolContext()
	require.NoError(t, err)
	require.Equal(t, []PlannedRoute{source, target}, first.Routes)
	p.Routes = []PlannedRoute{source}
	require.Error(t, s.SetProtocolContext(p), "missing destination for planned hook")
	p.Routes = []PlannedRoute{source, target}
	require.NoError(t, s.SetProtocolContext(p))
	same, err := s.ProtocolContext()
	require.NoError(t, err)
	require.Equal(t, first.Generation, same.Generation)
	p.Routes[1].BridgeProvider = ""
	require.NoError(t, s.SetProtocolContext(p))
	unknown, err := s.ProtocolContext()
	require.NoError(t, err)
	require.NotEqual(t, first.Generation, unknown.Generation)
	s.Executions = []Execution{dst}
	p.Selections = []ExecutionSelection{{Kind: dst.Kind, ExecutionID: dst.ExecutionID, ChainID: dst.ChainID, ObservationID: dst.ObservationID()}}
	require.Error(t, s.SetProtocolContext(p), "unplanned provider")
	p.Routes[1] = target
	require.NoError(t, s.SetProtocolContext(p))
	p.Routes[0].BridgeProvider = "across"
	require.Error(t, s.SetProtocolContext(p), "source cannot claim a bridge provider")
}

func TestBadProtocolDoesNotBreakOtherConsumers(t *testing.T) {
	for _, raw := range []string{`"bad"`, `{"version":3}`, `{"version":2,"execution_status":"pending","generation":"wrong"}`} {
		s := fixtures()["same_chain_deposit"]
		s.Protocol = json.RawMessage(raw)
		_, err := Marshal(s)
		require.Error(t, err)
		data, err := json.Marshal(s)
		require.NoError(t, err)
		got, err := Unmarshal(Subject(intentID), data)
		require.NoError(t, err)
		require.Equal(t, s.Executions, got.Executions)
		_, err = got.ProtocolContext()
		require.Error(t, err)
	}
}
