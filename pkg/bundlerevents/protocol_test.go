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
	require.NoError(t, s.SetProtocolContext(ProtocolContext{Owner: OwnerBundler, ExecutionStatus: "pending"}))
	p, err = s.ProtocolContext()
	require.NoError(t, err)
	require.False(t, p.Ready)
	p.Owner = OwnerPersephone
	require.Error(t, s.SetProtocolContext(*p))
	p.Ready = true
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

func TestBadProtocolDoesNotBreakOtherConsumers(t *testing.T) {
	for _, raw := range []string{`"bad"`, `{"version":2}`, `{"version":1,"execution_status":"pending","owner":"bundler","generation":"wrong"}`} {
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
