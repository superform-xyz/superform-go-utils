package txmngr

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"math/rand"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	mock2 "github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/superform-xyz/superform-go-utils/evm/txmngr/mock"
	"github.com/superform-xyz/superform-go-utils/evm/txmngr/txmngr_provider"
	"github.com/superform-xyz/superform-go-utils/evm/txmngr/txmngr_provider/mem"
)

// laneSpyQ records the statements a tick issues. New counts as one because an
// idle lane builds exactly one query from it, the ready-row SELECT.
type laneSpyQ struct {
	txmngr_provider.TransactionsQ
	countErr error

	mu         sync.Mutex
	statements int
	lanes      []uint64
}

type laneSpyLock struct {
	txmngr_provider.LaneLock
	q *laneSpyQ
}

func (q *laneSpyQ) record() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.statements++
}

// take returns and clears what was recorded since the last call.
func (q *laneSpyQ) take() (int, []uint64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	statements, lanes := q.statements, slices.Sorted(slices.Values(q.lanes))
	q.statements, q.lanes = 0, nil
	return statements, lanes
}

func (q *laneSpyQ) New() txmngr_provider.TransactionsQ {
	q.record()
	return q.TransactionsQ.New()
}

func (q *laneSpyQ) CountByChain(ctx context.Context, statuses ...txmngr_provider.TxStatus) (map[uint64]uint64, error) {
	q.record()
	counts, err := q.TransactionsQ.CountByChain(ctx, statuses...)
	if q.countErr != nil {
		return counts, q.countErr
	}
	return counts, err
}

func (q *laneSpyQ) MaxAssignedNonce(ctx context.Context, sender common.Address, chainID uint64) (uint64, bool, error) {
	q.record()
	return q.TransactionsQ.MaxAssignedNonce(ctx, sender, chainID)
}

func (q *laneSpyQ) TryLockLane(
	ctx context.Context, sender common.Address, chainID uint64,
) (txmngr_provider.LaneLock, bool, error) {
	q.record()
	q.mu.Lock()
	q.lanes = append(q.lanes, chainID)
	q.mu.Unlock()
	lock, locked, err := q.TransactionsQ.TryLockLane(ctx, sender, chainID)
	return laneSpyLock{LaneLock: lock, q: q}, locked, err
}

func (l laneSpyLock) Unlock() error {
	l.q.record()
	return l.LaneLock.Unlock()
}

// newLaneSpyManager builds a manager for chains 1..chains over the seeded rows.
func newLaneSpyManager(t *testing.T, chains int, seed ...txmngr_provider.Transaction) (*txManager, *laneSpyQ) {
	t.Helper()

	auth := newSigner(t)
	rows := make(map[string]txmngr_provider.Transaction, len(seed))
	for _, tx := range seed {
		rows[tx.ID] = tx
	}
	q := &laneSpyQ{TransactionsQ: mem.NewTransactionsQ(rows)}
	clients := make(map[uint64]EthClient, chains)
	for chainID := uint64(1); chainID <= uint64(chains); chainID++ {
		cl := mock.NewEthClient(t)
		cl.On("PendingNonceAt", mock2.Anything, auth.From).Maybe().Return(uint64(0), nil)
		cl.On("SuggestGasPrice", mock2.Anything).Maybe().Return(big.NewInt(100), nil)
		cl.On("SendTransaction", mock2.Anything, mock2.Anything).Maybe().Return(nil)
		clients[chainID] = cl
	}
	mngr := New(q, clients, auth.From, nil, nil,
		func(uint64) (*bind.TransactOpts, error) { return auth, nil }).(*txManager)
	return mngr, q
}

func laneRow(chainID uint64, status txmngr_provider.TxStatus, nextAction time.Time) txmngr_provider.Transaction {
	return txmngr_provider.Transaction{
		ID:           fmt.Sprintf("%s-%d", status, chainID),
		ChainID:      chainID,
		Address:      common.HexToAddress("0x01"),
		Value:        big.NewInt(0),
		GasLimit:     21_000,
		Status:       status,
		NextActionAt: nextAction,
		CreatedAt:    nextAction,
		UpdatedAt:    nextAction,
	}
}

func TestIdleTickTakesNoLaneLock(t *testing.T) {
	t.Parallel()

	for _, chains := range []int{4, 14} {
		t.Run(fmt.Sprintf("%d chains", chains), func(t *testing.T) {
			t.Parallel()

			// Finished rows are not work.
			mngr, q := newLaneSpyManager(t, chains,
				laneRow(1, txmngr_provider.SucceedTxStatus, time.Now().Add(-time.Hour)),
				laneRow(2, txmngr_provider.FailedTxStatus, time.Now().Add(-time.Hour)),
				laneRow(3, txmngr_provider.ErroredTxStatus, time.Now().Add(-time.Hour)))
			for range 5 {
				mngr.processTxs(t.Context())
				statements, lanes := q.take()
				require.Empty(t, lanes)
				require.Equal(t, 1, statements, "an idle tick is one count")
			}
		})
	}
}

func TestNewRowOnLastChainIsPickedUpOnNextTick(t *testing.T) {
	t.Parallel()

	mngr, q := newLaneSpyManager(t, 14)
	mngr.processTxs(t.Context())
	id, err := mngr.SendTxAsync(t.Context(), 14, common.HexToAddress("0x01"), nil, 21_000, nil, nil, nil)
	require.NoError(t, err)
	q.take()

	mngr.processTxs(t.Context())

	_, lanes := q.take()
	require.Equal(t, []uint64{14}, lanes)
	stored, err := q.FilterByIds(id).Get()
	require.NoError(t, err)
	require.Equal(t, txmngr_provider.ConfirmingTxStatus, stored.Status)
	require.Equal(t, ptr(uint64(0)), stored.AssignedNonce)
}

func TestMoreBusyChainsThanWorkersAreAllServed(t *testing.T) {
	t.Parallel()

	busy := []uint64{1, 2, 3, 5, 7, 8, 11, 13, 14}
	seed := make([]txmngr_provider.Transaction, 0, len(busy))
	statuses := txmngr_provider.ActiveStatuses()
	for i, chainID := range busy {
		seed = append(seed, laneRow(chainID, statuses[i%len(statuses)], time.Now().Add(-time.Second)))
	}
	mngr, q := newLaneSpyManager(t, 14, seed...)

	// Nine chains at four per tick need three ticks; the third wraps around.
	for _, want := range [][]uint64{{1, 2, 3, 5}, {7, 8, 11, 13}, {1, 2, 3, 14}} {
		mngr.processTxs(t.Context())
		_, lanes := q.take()
		require.Equal(t, want, lanes)
	}
	for _, tx := range seed {
		stored, err := q.FilterByIds(tx.ID).Get()
		require.NoError(t, err)
		require.Equal(t, ptr(uint64(0)), stored.AssignedNonce, tx.ID)
	}
}

// A chain with work must be visited within one full rotation however the other
// chains' work comes and goes.
func TestBusyChainIsNotStarvedByChangingActiveSet(t *testing.T) {
	t.Parallel()

	const chains, maxGap = 14, 4 // ceil(14 chains / 4 per tick)
	clients := make(map[uint64]EthClient, chains)
	for chainID := uint64(1); chainID <= chains; chainID++ {
		clients[chainID] = nil
	}
	random := rand.New(rand.NewSource(1))
	for steady := uint64(1); steady <= chains; steady++ {
		mngr := New(nil, clients, common.Address{}, nil, nil, nil).(*txManager)
		gap := 0
		for tick := range 5_000 {
			active := map[uint64]uint64{steady: 1}
			for chainID := uint64(1); chainID <= chains; chainID++ {
				if random.Intn(2) == 0 {
					active[chainID] = 1
				}
			}
			picked := mngr.nextWorkChainIDs(maxChainWorkers, active)
			require.Len(t, picked, min(maxChainWorkers, len(active)), "no worker idles while a chain has work")
			gap++
			if slices.Contains(picked, steady) {
				gap = 0
			}
			require.Less(t, gap, maxGap, "chain %d starved at tick %d", steady, tick)
		}
	}
}

func TestActiveChainWithoutClientIsIgnored(t *testing.T) {
	t.Parallel()

	orphan := laneRow(999, txmngr_provider.PendingTxStatus, time.Now().Add(-time.Second))
	mngr, q := newLaneSpyManager(t, 14, orphan)

	mngr.processTxs(t.Context())

	statements, lanes := q.take()
	require.Empty(t, lanes)
	require.Equal(t, 1, statements)
	stored, err := q.FilterByIds(orphan.ID).Get()
	require.NoError(t, err)
	require.Equal(t, orphan, *stored, "a row no client can advance must not be rescheduled")
}

func TestCountFailureFallsBackToRotation(t *testing.T) {
	t.Parallel()

	due := laneRow(6, txmngr_provider.PendingTxStatus, time.Now().Add(-time.Second))
	// The spy returns its counts along with the error; they must not be trusted.
	mngr, q := newLaneSpyManager(t, 6, due)
	q.countErr = errors.New("count failed")

	for _, want := range [][]uint64{{1, 2, 3, 4}, {1, 2, 5, 6}, {3, 4, 5, 6}} {
		mngr.processTxs(t.Context())
		_, lanes := q.take()
		require.Equal(t, want, lanes)
	}
	stored, err := q.FilterByIds(due.ID).Get()
	require.NoError(t, err)
	require.Equal(t, txmngr_provider.ConfirmingTxStatus, stored.Status, "a count failure must not hold work back")
}
