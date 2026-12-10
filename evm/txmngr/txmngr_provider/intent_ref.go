package txmngr_provider

// IntentRefOwner says what holds an intent reference.
type IntentRefOwner uint8

const (
	// IntentRefUnowned: nothing holds the reference yet.
	IntentRefUnowned IntentRefOwner = iota + 1
	// IntentRefSealed: SealIntentRef closed the reference.
	IntentRefSealed
	// IntentRefTransaction: a queued transaction owns the reference.
	IntentRefTransaction
)

// IntentRef is the state of one intent reference.
type IntentRef struct {
	Owner IntentRefOwner
	// TransactionID is the owning transaction when Owner is
	// IntentRefTransaction, and empty otherwise.
	TransactionID string
}

// SealOutcome says how SealIntentRef resolved the race for an intent reference.
type SealOutcome uint8

const (
	// SealCreated: this call sealed the reference.
	SealCreated SealOutcome = iota + 1
	// SealAlreadyPresent: an earlier call sealed the reference.
	SealAlreadyPresent
	// SealLostToTransaction: a transaction owned the reference first.
	SealLostToTransaction
)

// SealResult reports what holds an intent reference after SealIntentRef.
type SealResult struct {
	Outcome SealOutcome
	// TransactionID is the owning transaction when Outcome is
	// SealLostToTransaction, and empty otherwise.
	TransactionID string
}
