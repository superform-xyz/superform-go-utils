package pg

import (
	"database/sql"
	"fmt"
	"math/big"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"

	"github.com/superform-xyz/superform-go-utils/evm/txmngr/txmngr_provider"
)

// postgresURLEnv names a PostgreSQL URL whose role may create databases. Tests
// that need a real server create a throwaway database there and drop it after.
const postgresURLEnv = "TXMNGR_TEST_POSTGRES_URL"

// transactionsSchema is the subset of the consumer's schema these tests write.
// The status enum and the two unique partial indexes are what the provider
// relies on: ON CONFLICT names them as arbiters.
const transactionsSchema = `
CREATE TYPE tx_status_enum AS ENUM ('succeed', 'errored', 'processing', 'confirming', 'pending', 'failed', 'sealed');
CREATE TABLE transactions (
    id                    UUID PRIMARY KEY,
    chain_id              BIGINT NOT NULL,
    intent_id             VARCHAR(66),
    operation_key         TEXT,
    payload_hash          TEXT,
    sender                VARCHAR,
    address               VARCHAR NOT NULL,
    value                 TEXT,
    data                  BYTEA,
    gas_limit             BIGINT NOT NULL DEFAULT 0,
    raw_authorizations    JSON,
    assigned_nonce        BIGINT,
    raw_tx                JSONB NOT NULL DEFAULT '{}'::JSONB,
    raw_receipt           JSONB NOT NULL DEFAULT '{}'::JSONB,
    status                tx_status_enum NOT NULL DEFAULT 'pending',
    msg                   TEXT NOT NULL DEFAULT '',
    next_action_at        TIMESTAMPTZ NOT NULL,
    broadcast_pending     BOOLEAN NOT NULL DEFAULT FALSE,
    rejected_attempt_hash VARCHAR(66),
    nonce_consumed_at     TIMESTAMPTZ,
    notified_at           TIMESTAMPTZ,
    notification_attempts INTEGER NOT NULL DEFAULT 0,
    next_notification_at  TIMESTAMPTZ NOT NULL,
    notification_error    TEXT NOT NULL DEFAULT '',
    updated_at            TIMESTAMP NOT NULL,
    created_at            TIMESTAMP NOT NULL
);
CREATE UNIQUE INDEX transactions_operation_key_idx ON transactions (operation_key) WHERE operation_key IS NOT NULL;
CREATE UNIQUE INDEX transactions_intent_id_unique_idx ON transactions (intent_id) WHERE intent_id IS NOT NULL;
`

// newTestDB creates a throwaway database with transactionsSchema and drops it
// when the test ends.
func newTestDB(t *testing.T) *sqlx.DB {
	t.Helper()

	rawURL := os.Getenv(postgresURLEnv)
	if rawURL == "" {
		t.Skipf("%s is not set", postgresURLEnv)
	}
	admin, err := sqlx.Open("pgx", rawURL)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })

	name := "txmngr_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = admin.Exec("CREATE DATABASE " + name)
	require.NoError(t, err)

	parsed, err := url.Parse(rawURL)
	require.NoError(t, err)
	parsed.Path = "/" + name
	db, err := sqlx.Open("pgx", parsed.String())
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
		_, dropErr := admin.Exec("DROP DATABASE " + name + " WITH (FORCE)")
		require.NoError(t, dropErr)
	})
	_, err = db.Exec(transactionsSchema)
	require.NoError(t, err)
	return db
}

func newRow(intentID string, status txmngr_provider.TxStatus) txmngr_provider.Transaction {
	now := time.Now()
	return txmngr_provider.Transaction{
		ID:                 uuid.NewString(),
		IntentID:           &intentID,
		ChainID:            1,
		Sender:             common.HexToAddress("0x1"),
		Value:              new(big.Int),
		Status:             status,
		NextActionAt:       now.Add(-time.Second),
		NextNotificationAt: now.Add(-time.Second),
		CreatedAt:          now,
		UpdatedAt:          now,
	}
}

func TestPostgresIntentRefHasOneHolder(t *testing.T) {
	t.Parallel()

	q := NewTransactionsQ(newTestDB(t))
	ctx := t.Context()

	seal := newRow("sealed", txmngr_provider.SealedTxStatus)
	holder, err := q.InsertOrGetByIntentID(ctx, seal)
	require.NoError(t, err)
	require.Equal(t, seal.ID, holder.ID)
	require.Equal(t, txmngr_provider.SealedTxStatus, holder.Status)

	holder, err = q.InsertOrGetByIntentID(ctx, newRow("sealed", txmngr_provider.SealedTxStatus))
	require.NoError(t, err)
	require.Equal(t, seal.ID, holder.ID, "a second writer must observe the first holder")

	_, err = q.InsertOrGet(newRow("sealed", txmngr_provider.PendingTxStatus))
	require.ErrorIs(t, err, txmngr_provider.ErrIntentRefSealed)

	owner := newRow("claimed", txmngr_provider.PendingTxStatus)
	_, err = q.InsertOrGet(owner)
	require.NoError(t, err)
	_, err = q.InsertOrGet(newRow("claimed", txmngr_provider.PendingTxStatus))
	require.ErrorIs(t, err, txmngr_provider.ErrIntentRefClaimed)
	require.ErrorContains(t, err, owner.ID)

	holder, err = q.InsertOrGetByIntentID(ctx, newRow("claimed", txmngr_provider.SealedTxStatus))
	require.NoError(t, err)
	require.Equal(t, owner.ID, holder.ID)
	require.Equal(t, txmngr_provider.PendingTxStatus, holder.Status)

	holder, err = q.GetByIntentID(ctx, "claimed")
	require.NoError(t, err)
	require.Equal(t, owner.ID, holder.ID)
	_, err = q.GetByIntentID(ctx, "unknown")
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestPostgresSealedRowIsInert(t *testing.T) {
	t.Parallel()

	q := NewTransactionsQ(newTestDB(t))
	seal := newRow("ref", txmngr_provider.SealedTxStatus)
	_, err := q.InsertOrGetByIntentID(t.Context(), seal)
	require.NoError(t, err)

	active, err := q.New().FilterByStatuses(txmngr_provider.ActiveStatuses()...).FilterReadyBefore(time.Now()).Select()
	require.NoError(t, err)
	require.Empty(t, active, "a seal must never be processed")
	outbox, err := q.New().FilterNotificationReadyBefore(time.Now()).Select()
	require.NoError(t, err)
	require.Empty(t, outbox, "a seal must never be notified")
	counts, err := q.CountByChain(t.Context(), txmngr_provider.ActiveStatuses()...)
	require.NoError(t, err)
	require.Empty(t, counts, "a seal must never count as active work")

	revived := seal
	revived.Status = txmngr_provider.PendingTxStatus
	require.ErrorIs(t, q.UpdateIfActive(revived), txmngr_provider.ErrStaleTransaction)
	seal.NotifiedAt = &seal.CreatedAt
	require.ErrorIs(t, q.UpdateNotification(seal), txmngr_provider.ErrStaleTransaction)
}

// TestPostgresSealRacesInsert races a seal against an enqueue for each ref:
// exactly one holds the unique key and the loser names the winner.
func TestPostgresSealRacesInsert(t *testing.T) {
	t.Parallel()

	q := NewTransactionsQ(newTestDB(t))
	const refs = 100
	for i := range refs {
		ref := fmt.Sprintf("ref-%d", i)
		seal := newRow(ref, txmngr_provider.SealedTxStatus)
		enqueue := newRow(ref, txmngr_provider.PendingTxStatus)
		var (
			wg        sync.WaitGroup
			holder    *txmngr_provider.Transaction
			sealErr   error
			insertErr error
		)
		// Both writers wait on one barrier so neither gets a head start.
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			holder, sealErr = q.InsertOrGetByIntentID(t.Context(), seal)
		}()
		go func() {
			defer wg.Done()
			<-start
			_, insertErr = q.InsertOrGet(enqueue)
		}()
		close(start)
		wg.Wait()

		require.NoError(t, sealErr)
		stored, err := q.GetByIntentID(t.Context(), ref)
		require.NoError(t, err)
		require.Equal(t, holder.ID, stored.ID, "ref %s: the seal must report the committed holder", ref)
		switch holder.ID {
		case seal.ID:
			require.ErrorIs(t, insertErr, txmngr_provider.ErrIntentRefSealed, "ref %s", ref)
		case enqueue.ID:
			require.NoError(t, insertErr, "ref %s", ref)
		default:
			t.Fatalf("ref %s: unexpected holder %s", ref, holder.ID)
		}
	}
}
