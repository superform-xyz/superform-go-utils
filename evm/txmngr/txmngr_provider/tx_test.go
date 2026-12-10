package txmngr_provider

import (
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"
)

// Any trace of an attempt or a reserved nonce voids the never-broadcast proof.
func TestNeverBroadcastNeedsTheUnsignedAbandonment(t *testing.T) {
	abandoned := func() Transaction {
		return Transaction{Status: ErroredTxStatus, Msg: UnsignedExpiryReason}
	}
	base := abandoned()
	require.True(t, base.NeverBroadcast())

	nonce, hash, now := uint64(7), "0x01", time.Now()
	for name, mutate := range map[string]func(*Transaction){
		"other status":      func(tx *Transaction) { tx.Status = FailedTxStatus },
		"other message":     func(tx *Transaction) { tx.Msg = "execution reverted" },
		"assigned nonce":    func(tx *Transaction) { tx.AssignedNonce = &nonce },
		"signed attempt":    func(tx *Transaction) { tx.Tx = types.NewTx(&types.LegacyTx{Nonce: nonce}) },
		"receipt":           func(tx *Transaction) { tx.Receipt = &types.Receipt{} },
		"consumed nonce":    func(tx *Transaction) { tx.NonceConsumedAt = &now },
		"rejected attempt":  func(tx *Transaction) { tx.RejectedAttemptHash = &hash },
		"broadcast pending": func(tx *Transaction) { tx.BroadcastPending = true },
	} {
		t.Run(name, func(t *testing.T) {
			tx := abandoned()
			mutate(&tx)
			require.False(t, tx.NeverBroadcast())
		})
	}
}
