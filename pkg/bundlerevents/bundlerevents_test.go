package bundlerevents

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	natsjs "github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/require"
	"github.com/superform-xyz/superform-go-utils/pkg/jetstream"
)

var update = flag.Bool("update", false, "rewrite the golden snapshot fixtures")

const (
	intentID    = "0x1111111111111111111111111111111111111111111111111111111111111111"
	sourceHash  = "0x2222222222222222222222222222222222222222222222222222222222222222"
	userAddress = "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed"
	usdcBase    = "0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913"
	usdcArb     = "0xaf88d065e77c8cC2239327C5EDb3A432268e5831"
)

func fees(bridge float64) *FeeBreakdown {
	return &FeeBreakdown{
		ExternalFees: map[string]float64{"BRIDGE_FEE": bridge},
		SuperformFees: []Fee{
			{Type: "hook_fee", AmountUsd: "0.05"}, {Type: "account_creation_fee", AmountUsd: "0"},
			{Type: "execution_fee", AmountUsd: "0.012"}, {Type: "native_fee", AmountUsd: "0"},
		},
	}
}

func userOp() Execution {
	return Execution{
		Kind: ExecutionKindUserOp, IntentID: intentID, ExecutionID: "8453:userop-1", ChainID: 8453,
		TransactionHash: sourceHash,
		Sender:          "0x3333333333333333333333333333333333333333",
	}
}

func destination() Execution {
	return Execution{
		Kind: ExecutionKindDestination, IntentID: intentID, ExecutionID: "42161:dest-1", ChainID: 42161,
		TransactionHash: "0x4444444444444444444444444444444444444444444444444444444444444444",
		Sender:          "0x3333333333333333333333333333333333333333",
		Destination:     &DestinationContext{BridgeProvider: "across", OriginChainID: 8453, ProviderMessageID: "8453:1234"},
	}
}

func submission() *Submission {
	return &Submission{
		Account:     "0x3333333333333333333333333333333333333333",
		SubmittedAt: time.Date(2026, 12, 9, 10, 0, 0, 123456000, time.UTC),
		ExpiresAt:   time.Date(2026, 12, 9, 10, 30, 0, 0, time.UTC),
		ExpectedTokenIns: []TokenAmount{
			{ChainID: 8453, TokenAddress: strings.ToLower(usdcBase), Amount: "1000000"},
		},
	}
}

// fixtures cover the shapes every consumer must handle.
func fixtures() map[string]*TransactionSnapshot {
	created := time.Date(2026, 12, 9, 9, 59, 58, 987654000, time.UTC)
	return map[string]*TransactionSnapshot{
		"same_chain_deposit": {
			TransactionID: intentID, Revision: 3, CreatedAt: created,
			Transaction: Transaction{
				Actions:           []string{"deposit"},
				ChainTransactions: []ChainTransaction{{ChainID: 8453, ExecutionType: "user_op", Hash: new(sourceHash), Status: "completed"}},
				Destinations: []TokenEntry{{Address: "0xe9F5F3Df4d8E4Fbb1a0d1e8ED3e0A6c3cFa1A0b1", Amount: "990000000000000000",
					AmountUsd: 1.01, ChainID: 8453, Name: "Superform USDC", Price: 1.02, Symbol: "svUSDC", Type: "token"}},
				EstimatedRecoveredBalances: []TokenEntry{},
				FeeBreakdown:               fees(0),
				Sources:                    []TokenEntry{{Address: usdcBase, Amount: "1000000", AmountUsd: 1, ChainID: 8453, Logo: "https://example.com/usdc.png?a=1&b=<2>", Name: "USD Coin", Price: 1, Symbol: "USDC", Type: "token"}},
				Status:                     "completed",
				Timestamp:                  uint64(created.Unix()),
				TransactionID:              intentID,
				UserAddress:                userAddress,
			},
			Submission: submission(),
			Executions: []Execution{userOp()},
		},
		"cross_chain_across": {
			TransactionID: intentID, Revision: 7, CreatedAt: created,
			Transaction: Transaction{
				Actions: []string{"deposit"},
				ChainTransactions: []ChainTransaction{
					{ChainID: 8453, ExecutionType: "user_op", Hash: new(sourceHash), Status: "completed"},
					{ChainID: 42161, ExecutionType: "destination_execution", Hash: nil, Status: "pending"},
				},
				Destinations:               []TokenEntry{{Address: usdcArb, Amount: "998000", ChainID: 42161, Type: "token"}},
				Errors:                     []string{"Destination execution is waiting for the bridge to deliver funds."},
				EstimatedRecoveredBalances: []TokenEntry{{Address: usdcBase, Amount: "12", ChainID: 8453}},
				FeeBreakdown:               fees(0.21),
				Sources:                    []TokenEntry{{Address: usdcBase, Amount: "1000000", ChainID: 8453, Type: "token"}},
				Status:                     "pending",
				Timestamp:                  uint64(created.Unix()),
				TransactionID:              intentID,
				UserAddress:                userAddress,
			},
			Submission: submission(),
			Executions: sortedExecutions(userOp(), destination()),
		},
		"hypercore_actions": {
			TransactionID: intentID, Revision: 2, CreatedAt: created,
			Transaction: Transaction{
				Actions:                    []string{"send"},
				ChainTransactions:          []ChainTransaction{{ChainID: 999, ExecutionType: "user_op", Hash: new(sourceHash), Status: "completed"}},
				Destinations:               []TokenEntry{},
				EstimatedRecoveredBalances: []TokenEntry{},
				FeeBreakdown:               fees(0),
				ProtocolActions: []ProtocolAction{
					{ChainID: 999, EvmLogIndex: 4, EvmTransactionHash: sourceHash,
						ExecutionID: "999:userop-1", HookID: "hook-1", ID: "action-1", OccurrenceID: "0", Status: "confirmed",
						Hypercore: &HypercoreProtocolAction{Account: userAddress, CorewriterActionID: 7, Kind: "usd_class_transfer",
							TransactionHash: "0x5555555555555555555555555555555555555555555555555555555555555555"}},
					{ChainID: 999, ID: "action-2", HookID: "hook-2", OccurrenceID: "1", Status: "submitted",
						Hypercore: &HypercoreProtocolAction{Kind: "builder_fee_approval"}},
				},
				Sources:       []TokenEntry{{Address: "0xb88339CB7199b77E23DB6E890353E22632Ba630f", Amount: "5000000", ChainID: 999, Type: "token"}},
				Status:        "pending",
				Timestamp:     uint64(created.Unix()),
				TransactionID: intentID,
				UserAddress:   userAddress,
			},
			Executions: []Execution{},
		},
		"visible_stub": {
			TransactionID: intentID, Revision: 1, CreatedAt: created,
			Transaction: Transaction{
				Actions:                    []string{"unknown"},
				ChainTransactions:          []ChainTransaction{{ChainID: 8453, ExecutionType: "user_op", Status: "pending"}},
				Destinations:               []TokenEntry{},
				EstimatedRecoveredBalances: []TokenEntry{},
				FeeBreakdown:               fees(0),
				Sources:                    []TokenEntry{},
				Status:                     "pending",
				Timestamp:                  uint64(created.Unix()),
				TransactionID:              intentID,
				UserAddress:                "0x0000000000000000000000000000000000000000",
			},
			Executions: []Execution{},
		},
	}
}

func sortedExecutions(executions ...Execution) []Execution {
	slices.SortFunc(executions, func(a, b Execution) int { return strings.Compare(a.ObservationID(), b.ObservationID()) })
	return executions
}

func TestGoldenFixtures(t *testing.T) {
	for name, snapshot := range fixtures() {
		t.Run(name, func(t *testing.T) {
			payload, err := Marshal(snapshot)
			require.NoError(t, err)
			path := filepath.Join("testdata", name+".json")
			if *update {
				require.NoError(t, os.WriteFile(path, append(payload, '\n'), 0o644))
			}
			golden, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, string(bytes.TrimSuffix(golden, []byte("\n"))), string(payload))

			decoded, err := Unmarshal(Subject(intentID), payload)
			require.NoError(t, err)
			again, err := Marshal(decoded)
			require.NoError(t, err)
			require.Equal(t, string(payload), string(again), "decoding and re-encoding is byte-stable")
		})
	}
}

func TestObservationIDMatchesBundlerExecutionEventID(t *testing.T) {
	// Values computed by bundler/proto/executionevents.ExecutionEventID for the same references.
	require.Equal(t, "8fbdb74380882504c535337ce69b2a9a54a659dd725701b764358609e7175c6d", userOp().ObservationID())
	require.Equal(t, "05f248340492619e02be88ad0a718e54f895ad7fc4382e56358bac760cb5bb3b", destination().ObservationID())
}

func TestPublicBodyMatchesBundlerEncoding(t *testing.T) {
	tx := fixtures()["hypercore_actions"].Transaction
	var buf bytes.Buffer
	require.NoError(t, WriteJSON(&buf, DetailResponse{Transaction: &tx}))
	body := buf.String()
	require.True(t, strings.HasSuffix(body, "}\n"), "the REST producer ends with a newline")
	require.Contains(t, body, `"protocol_actions":[`)
	require.Contains(t, body, `"errors":null`, "nil errors render as null, as in Bundler")

	summary := tx.Summary()
	buf.Reset()
	require.NoError(t, WriteJSON(&buf, ListResponse{Transactions: []Transaction{summary}}))
	require.NotContains(t, buf.String(), "protocol_actions")
	require.NotContains(t, buf.String(), "total_count", "zero totals are omitted, as in Bundler")
	require.NotNil(t, tx.ProtocolActions, "Summary does not modify the detail")

	logo := fixtures()["same_chain_deposit"].Transaction
	buf.Reset()
	require.NoError(t, WriteJSON(&buf, logo))
	require.Contains(t, buf.String(), "?a=1&b=<2>", "HTML is not escaped")
}

func TestMarshalRejectsInvalidSnapshots(t *testing.T) {
	for name, mutate := range map[string]func(*TransactionSnapshot){
		"uppercase id":         func(s *TransactionSnapshot) { s.TransactionID = strings.ToUpper(s.TransactionID) },
		"zero revision":        func(s *TransactionSnapshot) { s.Revision = 0 },
		"no created_at":        func(s *TransactionSnapshot) { s.CreatedAt = time.Time{} },
		"public id mismatch":   func(s *TransactionSnapshot) { s.Transaction.TransactionID = "0x2" },
		"unknown status":       func(s *TransactionSnapshot) { s.Transaction.Status = "stuck" },
		"unknown action":       func(s *TransactionSnapshot) { s.Transaction.Actions = []string{"bridge"} },
		"no fee breakdown":     func(s *TransactionSnapshot) { s.Transaction.FeeBreakdown = nil },
		"bad submission":       func(s *TransactionSnapshot) { s.Submission.Account = "0x0000000000000000000000000000000000000000" },
		"expired before queue": func(s *TransactionSnapshot) { s.Submission.ExpiresAt = s.Submission.SubmittedAt.Add(-time.Hour) },
		"bad execution":        func(s *TransactionSnapshot) { s.Executions[0].Sender = strings.ToUpper(s.Executions[0].Sender) },
		"unordered executions": func(s *TransactionSnapshot) { s.Executions[0], s.Executions[1] = s.Executions[1], s.Executions[0] },
		"duplicate executions": func(s *TransactionSnapshot) { s.Executions[1] = s.Executions[0] },
		"source with message":  func(s *TransactionSnapshot) { s.Executions = []Execution{withDestination(userOp())} },
		"destination no message": func(s *TransactionSnapshot) {
			e := destination()
			e.Destination = nil
			s.Executions = []Execution{e}
		},
		"too large": func(s *TransactionSnapshot) { s.Transaction.Errors = []string{strings.Repeat("x", MaxMessageBytes)} },
	} {
		t.Run(name, func(t *testing.T) {
			snapshot := fixtures()["cross_chain_across"]
			mutate(snapshot)
			_, err := Marshal(snapshot)
			require.Error(t, err)
		})
	}
}

func withDestination(e Execution) Execution {
	e.Destination = destination().Destination
	return e
}

func TestUnmarshalChecksIdentityOnly(t *testing.T) {
	payload, err := Marshal(fixtures()["hypercore_actions"])
	require.NoError(t, err)

	evolved := strings.Replace(string(payload), `"kind":"usd_class_transfer"`, `"kind":"spot_order","new_field":true`, 1)
	evolved = strings.Replace(evolved, `"status":"pending"`, `"status":"queued"`, 1)
	snapshot, err := Unmarshal(Subject(intentID), []byte(evolved))
	require.NoError(t, err, "unknown enum values and fields are tolerated")
	require.Equal(t, "queued", snapshot.Transaction.Status)

	_, err = Unmarshal(SubjectPrefix+sourceHash, payload)
	require.ErrorContains(t, err, "subject")
	_, err = Unmarshal(Subject(intentID), []byte(strings.Replace(string(payload), `"revision":2`, `"revision":0`, 1)))
	require.ErrorContains(t, err, "revision")
	_, err = Unmarshal(Subject(intentID), []byte("{"))
	require.Error(t, err)
	_, err = Unmarshal(Subject(intentID), nil)
	require.Error(t, err)
}

func TestSubjectAndMessageIDAreLowercase(t *testing.T) {
	upper := "0x" + strings.Repeat("AB", 32)
	require.Equal(t, "bundler.transactions.v1.0x"+strings.Repeat("ab", 32), Subject(upper))
	require.Equal(t, "0x"+strings.Repeat("ab", 32)+":12", MessageID(upper, 12))
}

func TestTransactionsStreamContract(t *testing.T) {
	provisioned := natsjs.StreamConfig{
		Name: StreamName, Subjects: []string{SubjectFilter},
		Storage: natsjs.FileStorage, Retention: natsjs.LimitsPolicy, Discard: natsjs.DiscardNew,
		Replicas: 3, MaxBytes: 5 << 30, MaxMsgSize: 1 << 20, MaxMsgsPerSubject: 1, Duplicates: 10 * time.Minute,
	}
	require.NoError(t, jetstream.ValidateStream(provisioned, TransactionsStream))
	provisioned.MaxAge = 30 * 24 * time.Hour
	require.ErrorIs(t, jetstream.ValidateStream(provisioned, TransactionsStream), jetstream.ErrContractMismatch,
		"snapshots must not expire: a new consumer rebuilds from the stream")
}
