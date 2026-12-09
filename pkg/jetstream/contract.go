package jetstream

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	natsjs "github.com/nats-io/nats.go/jetstream"
)

// ErrContractMismatch marks a provisioned stream or consumer whose config
// differs from the contract the application relies on.
var ErrContractMismatch = errors.New("jetstream contract mismatch")

// StreamContract is the stream shape provisioned in devops-infra. Every
// stream uses limits retention, file storage and DiscardNew, and never
// DiscardNewPerSubject, so a newer message on a subject replaces the older
// one when MaxMsgsPerSubject is set.
type StreamContract struct {
	Name     string
	Subjects []string
	// MaxAge 0 keeps messages until a size limit removes them.
	MaxAge     time.Duration
	MaxMsgSize int32
	// MaxMsgsPerSubject 1 keeps only the latest message per subject; 0 keeps all.
	MaxMsgsPerSubject int64
	Duplicates        time.Duration
}

// ConsumerContract is the durable pull-consumer shape provisioned in
// devops-infra. Consumers always deliver from the start of the stream with
// explicit acks, no server-side backoff and no inactivity expiry.
type ConsumerContract struct {
	Stream        string
	Durable       string
	FilterSubject string
	AckWait       time.Duration
	// MaxDeliver is exact; -1 is unlimited.
	MaxDeliver int
	// MaxAckPending is a ceiling: the provisioned value may be lower.
	MaxAckPending int
	// MaxRequestBatch is exact and also caps each pull.
	MaxRequestBatch int
}

// ValidateStream reports whether cfg matches want.
func ValidateStream(cfg natsjs.StreamConfig, want StreamContract) error {
	if cfg.Retention != natsjs.LimitsPolicy || cfg.Storage != natsjs.FileStorage ||
		cfg.Discard != natsjs.DiscardNew || cfg.DiscardNewPerSubject ||
		cfg.MaxAge != want.MaxAge || cfg.MaxMsgSize != want.MaxMsgSize ||
		cfg.MaxBytes < int64(want.MaxMsgSize) || (cfg.Replicas != 1 && cfg.Replicas != 3) ||
		cfg.Duplicates != want.Duplicates || cfg.MaxMsgs > 0 ||
		max(cfg.MaxMsgsPerSubject, 0) != want.MaxMsgsPerSubject ||
		!slices.Equal(cfg.Subjects, want.Subjects) {
		return fmt.Errorf("%w: stream %s", ErrContractMismatch, want.Name)
	}
	return nil
}

// ValidateConsumer reports whether cfg matches want.
func ValidateConsumer(cfg natsjs.ConsumerConfig, want ConsumerContract) error {
	filterOK := cfg.FilterSubject == want.FilterSubject ||
		(cfg.FilterSubject == "" && slices.Equal(cfg.FilterSubjects, []string{want.FilterSubject}))
	if cfg.Durable != want.Durable || cfg.AckPolicy != natsjs.AckExplicitPolicy || !filterOK ||
		cfg.DeliverPolicy != natsjs.DeliverAllPolicy || cfg.AckWait != want.AckWait ||
		cfg.MaxDeliver != want.MaxDeliver || cfg.MaxAckPending < 1 || cfg.MaxAckPending > want.MaxAckPending ||
		len(cfg.BackOff) != 0 || cfg.InactiveThreshold != 0 || cfg.MaxRequestBatch != want.MaxRequestBatch {
		return fmt.Errorf("%w: consumer %s/%s", ErrContractMismatch, want.Stream, want.Durable)
	}
	return nil
}

// CheckStream loads the stream without creating it and validates it.
func (c *Conn) CheckStream(ctx context.Context, want StreamContract) (natsjs.Stream, error) {
	stream, err := c.js.Stream(ctx, want.Name)
	if err != nil {
		return nil, fmt.Errorf("load stream %s: %w", want.Name, err)
	}
	if err := ValidateStream(stream.CachedInfo().Config, want); err != nil {
		return nil, err
	}
	return stream, nil
}

// CheckConsumer loads the durable consumer without creating it and validates it.
func (c *Conn) CheckConsumer(ctx context.Context, want ConsumerContract) (natsjs.Consumer, error) {
	consumer, err := c.js.Consumer(ctx, want.Stream, want.Durable)
	if err != nil {
		return nil, fmt.Errorf("load consumer %s/%s: %w", want.Stream, want.Durable, err)
	}
	if err := ValidateConsumer(consumer.CachedInfo().Config, want); err != nil {
		return nil, err
	}
	return consumer, nil
}
