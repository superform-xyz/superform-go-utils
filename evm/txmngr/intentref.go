package txmngr

import (
	"context"
	"database/sql"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/pkg/errors"

	"github.com/superform-xyz/superform-go-utils/evm/txmngr/txmngr_provider"
)

// ErrIntentRefOtherLane is returned by SealIntentRef when the intent reference
// is held on a different chain or by a different sender than the seal names,
// so the caller's lane cannot reason about it.
var ErrIntentRefOtherLane = errors.New("intent reference is held on another lane")

// SealIntentRef atomically closes intentRef so no transaction can ever be
// queued for it, unless a transaction already owns it. Exactly one of a
// concurrent SealIntentRef and SendTxAsync for the same reference wins; the
// loser learns the winner from this result or from SendTxAsync's
// txmngr_provider.ErrIntentRefSealed. The seal is inert: it is never
// processed, notified or counted as active.
func (m *txManager) SealIntentRef(ctx context.Context, chainID uint64, intentRef string) (txmngr_provider.SealResult, error) {
	if _, ok := m.clients[chainID]; !ok {
		return txmngr_provider.SealResult{}, errors.Errorf("unsupported chain ID: %d", chainID)
	}
	if strings.TrimSpace(intentRef) == "" {
		return txmngr_provider.SealResult{}, errors.New("sealing requires a non-empty intent reference")
	}

	now := time.Now()
	seal := txmngr_provider.Transaction{
		ID:                 uuid.New().String(),
		IntentID:           &intentRef,
		ChainID:            chainID,
		Sender:             m.sender,
		Value:              new(big.Int),
		Status:             txmngr_provider.SealedTxStatus,
		NextActionAt:       now,
		NextNotificationAt: now,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	owner, err := m.transactionsQ.InsertOrGetByIntentID(ctx, seal)
	if err != nil {
		return txmngr_provider.SealResult{}, fmt.Errorf("sealing intent reference %s: %w", intentRef, err)
	}
	if owner.ChainID != chainID || owner.Sender != m.sender {
		return txmngr_provider.SealResult{}, fmt.Errorf("%w: intent reference %s is held by transaction %s on chain %d sender %s",
			ErrIntentRefOtherLane, intentRef, owner.ID, owner.ChainID, owner.Sender.Hex())
	}
	switch {
	case owner.ID == seal.ID:
		return txmngr_provider.SealResult{Outcome: txmngr_provider.SealCreated}, nil
	case owner.Status == txmngr_provider.SealedTxStatus:
		return txmngr_provider.SealResult{Outcome: txmngr_provider.SealAlreadyPresent}, nil
	default:
		return txmngr_provider.SealResult{Outcome: txmngr_provider.SealLostToTransaction, TransactionID: owner.ID}, nil
	}
}

// LookupIntentRef reports what holds intentRef: nothing, a seal, or a
// transaction, whose ID it returns. A seal is never reported as a transaction.
func (m *txManager) LookupIntentRef(ctx context.Context, intentRef string) (txmngr_provider.IntentRef, error) {
	if strings.TrimSpace(intentRef) == "" {
		return txmngr_provider.IntentRef{}, errors.New("lookup requires a non-empty intent reference")
	}
	owner, err := m.transactionsQ.GetByIntentID(ctx, intentRef)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return txmngr_provider.IntentRef{Owner: txmngr_provider.IntentRefUnowned}, nil
	case err != nil:
		return txmngr_provider.IntentRef{}, fmt.Errorf("looking up intent reference %s: %w", intentRef, err)
	case owner.Status == txmngr_provider.SealedTxStatus:
		return txmngr_provider.IntentRef{Owner: txmngr_provider.IntentRefSealed}, nil
	default:
		return txmngr_provider.IntentRef{Owner: txmngr_provider.IntentRefTransaction, TransactionID: owner.ID}, nil
	}
}
