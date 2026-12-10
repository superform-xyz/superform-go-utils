package txmngr

import (
	"context"
	"fmt"
	"math/big"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"github.com/superform-xyz/superform-go-utils/evm/txmngr/txmngr_provider"
)

func TestSealIntentRefOutcomes(t *testing.T) {
	t.Parallel()

	f := newFixture(t, fixtureOpts{})
	ctx := t.Context()
	to := common.HexToAddress("0x0000000000000000000000000000000000000001")

	state, err := f.mngr.LookupIntentRef(ctx, "sealed")
	require.NoError(t, err)
	require.Equal(t, txmngr_provider.IntentRef{Owner: txmngr_provider.IntentRefUnowned}, state)

	result, err := f.mngr.SealIntentRef(ctx, uint64(chainId), "sealed")
	require.NoError(t, err)
	require.Equal(t, txmngr_provider.SealResult{Outcome: txmngr_provider.SealCreated}, result)

	result, err = f.mngr.SealIntentRef(ctx, uint64(chainId), "sealed")
	require.NoError(t, err)
	require.Equal(t, txmngr_provider.SealResult{Outcome: txmngr_provider.SealAlreadyPresent}, result)

	state, err = f.mngr.LookupIntentRef(ctx, "sealed")
	require.NoError(t, err)
	require.Equal(t, txmngr_provider.IntentRef{Owner: txmngr_provider.IntentRefSealed}, state)

	_, err = f.mngr.SendTxAsync(ctx, uint64(chainId), to, []byte("late"), 21_000, big.NewInt(0), nil, ptr("sealed"))
	require.ErrorIs(t, err, txmngr_provider.ErrIntentRefSealed)

	txID, err := f.mngr.SendTxAsync(ctx, uint64(chainId), to, []byte("first"), 21_000, big.NewInt(0), nil, ptr("claimed"))
	require.NoError(t, err)
	result, err = f.mngr.SealIntentRef(ctx, uint64(chainId), "claimed")
	require.NoError(t, err)
	require.Equal(t, txmngr_provider.SealResult{Outcome: txmngr_provider.SealLostToTransaction, TransactionID: txID}, result)
	state, err = f.mngr.LookupIntentRef(ctx, "claimed")
	require.NoError(t, err)
	require.Equal(t, txmngr_provider.IntentRef{Owner: txmngr_provider.IntentRefTransaction, TransactionID: txID}, state)

	_, err = f.mngr.SendTxAsync(ctx, uint64(chainId), to, []byte("second"), 21_000, big.NewInt(0), nil, ptr("claimed"))
	require.ErrorIs(t, err, txmngr_provider.ErrIntentRefClaimed)
}

func TestSealIntentRefRejectsOtherLane(t *testing.T) {
	t.Parallel()

	ref := "foreign"
	now := time.Now()
	f := newFixture(t, fixtureOpts{seed: map[string]txmngr_provider.Transaction{
		"foreign": {
			ID: "foreign", IntentID: &ref, ChainID: uint64(chainId), Sender: common.HexToAddress("0xdead"),
			Status: txmngr_provider.PendingTxStatus, NextActionAt: now, CreatedAt: now,
		},
	}})

	_, err := f.mngr.SealIntentRef(t.Context(), uint64(chainId), ref)
	require.ErrorIs(t, err, ErrIntentRefOtherLane)
	_, err = f.mngr.SealIntentRef(t.Context(), uint64(chainId)+1, "fresh")
	require.ErrorContains(t, err, "unsupported chain ID")
	_, err = f.mngr.SealIntentRef(t.Context(), uint64(chainId), " ")
	require.Error(t, err)
}

// TestSealedRowIsInert relies on the mock client failing any RPC call and on
// the callback recording any notification: a seal must cause neither.
func TestSealedRowIsInert(t *testing.T) {
	t.Parallel()

	notified := make(chan txmngr_provider.Transaction, 1)
	f := newFixture(t, fixtureOpts{managerOpts: []Option{
		WithOnStatusChange(func(_ context.Context, tx txmngr_provider.Transaction) error {
			notified <- tx
			return nil
		}),
	}})
	_, err := f.mngr.SealIntentRef(t.Context(), uint64(chainId), "ref")
	require.NoError(t, err)

	f.mngr.processTxs(t.Context())
	f.mngr.deliverStatusNotifications(t.Context())
	require.Empty(t, notified, "a seal must never be notified")

	counts, err := f.db.CountByChain(t.Context(), txmngr_provider.ActiveStatuses()...)
	require.NoError(t, err)
	require.Empty(t, counts, "a seal must never count as active work")
}

func TestSealIntentRefRacesSendTxAsync(t *testing.T) {
	t.Parallel()

	f := newFixture(t, fixtureOpts{})
	to := common.HexToAddress("0x0000000000000000000000000000000000000001")
	const refs = 200
	for i := range refs {
		ref := fmt.Sprintf("ref-%d", i)
		var (
			wg      sync.WaitGroup
			seal    txmngr_provider.SealResult
			sealErr error
			txID    string
			sendErr error
		)
		// Both writers wait on one barrier so neither gets a head start.
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			seal, sealErr = f.mngr.SealIntentRef(t.Context(), uint64(chainId), ref)
		}()
		go func() {
			defer wg.Done()
			<-start
			txID, sendErr = f.mngr.SendTxAsync(t.Context(), uint64(chainId), to, []byte(ref), 21_000, big.NewInt(0), nil, &ref)
		}()
		close(start)
		wg.Wait()
		requireSingleWinner(t, f.mngr, ref, seal, sealErr, txID, sendErr)
	}
}

// requireSingleWinner checks that exactly one of a racing seal and enqueue
// owns ref, that each loser names the winner, and that the lookup agrees.
func requireSingleWinner(
	t *testing.T,
	mngr TxManager,
	ref string,
	seal txmngr_provider.SealResult,
	sealErr error,
	txID string,
	sendErr error,
) {
	t.Helper()

	require.NoError(t, sealErr)
	state, err := mngr.LookupIntentRef(t.Context(), ref)
	require.NoError(t, err)
	switch seal.Outcome {
	case txmngr_provider.SealCreated:
		require.ErrorIs(t, sendErr, txmngr_provider.ErrIntentRefSealed, "ref %s", ref)
		require.Equal(t, txmngr_provider.IntentRef{Owner: txmngr_provider.IntentRefSealed}, state)
	case txmngr_provider.SealLostToTransaction:
		require.NoError(t, sendErr, "ref %s", ref)
		require.Equal(t, txID, seal.TransactionID)
		require.Equal(t, txmngr_provider.IntentRef{Owner: txmngr_provider.IntentRefTransaction, TransactionID: txID}, state)
	default:
		t.Fatalf("ref %s: unexpected seal outcome %d", ref, seal.Outcome)
	}
}
