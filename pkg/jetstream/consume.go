package jetstream

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nats-io/nats.go"
	natsjs "github.com/nats-io/nats.go/jetstream"
	"github.com/rs/zerolog/log"
)

// OutcomeKind says what happens to a delivered message.
type OutcomeKind int

const (
	// Ack after the handler's durable commit.
	Ack OutcomeKind = iota
	// Retry redelivers after a delay. On a consumer with a finite MaxDeliver,
	// a Retry on the final delivery becomes Poison.
	Retry
	// Poison quarantines the message and terminates it: it is never redelivered.
	Poison
)

// Outcome is a handler's verdict on one message. Reason is recorded with
// retries and quarantines; it must not contain payload data or secrets.
type Outcome struct {
	Kind   OutcomeKind
	Reason string
}

// Acked acknowledges a message.
func Acked() Outcome { return Outcome{Kind: Ack} }

// Retried asks for redelivery.
func Retried(reason string) Outcome { return Outcome{Kind: Retry, Reason: reason} }

// Poisoned quarantines a message that can never be processed.
func Poisoned(reason string) Outcome { return Outcome{Kind: Poison, Reason: reason} }

// Message is one delivery.
type Message struct {
	Subject string
	Data    []byte
	// Sequence is the stream sequence; it identifies the message for quarantine.
	Sequence uint64
	// Delivered counts deliveries of this message, including this one.
	Delivered uint64

	msg natsjs.Msg
}

// InProgress extends the ack deadline for a handler that needs longer than AckWait.
func (m Message) InProgress() error {
	if m.msg == nil {
		return nil
	}
	return m.msg.InProgress()
}

// Handler processes messages and durably records poisoned ones.
type Handler interface {
	Handle(ctx context.Context, msg Message) Outcome
	// Quarantine must be idempotent on msg.Sequence: a failed ack can deliver
	// an already quarantined message again.
	Quarantine(ctx context.Context, msg Message, reason string) error
}

// ConsumeOptions tune a consumer loop. The zero value is usable.
type ConsumeOptions struct {
	// Batch is the number of messages per pull, capped by the contract's
	// MaxRequestBatch. Messages in a batch are handled in order, so a batch
	// must finish within AckWait. Default 1.
	Batch int
	// RetryDelay maps a delivery count to the redelivery delay.
	// Default: 5s, 30s, 2m, then 5m.
	RetryDelay func(delivered uint64) time.Duration
	// Observe, when set, sees every outcome after it is applied.
	Observe func(Message, Outcome)
	// Sample, when set, receives consumer and stream state every 15s.
	Sample func(Sample)
}

// Sample is a point-in-time view of a consumer and its stream.
type Sample struct {
	Pending        uint64
	AckPending     int
	StreamBytes    uint64
	StreamMaxBytes int64
}

const (
	fetchWait      = 2 * time.Second
	sampleInterval = 15 * time.Second
	maxBackoff     = 30 * time.Second
	maxHoldDelay   = 10 * time.Second
)

// errFinalDeliveryLost means the broker will not deliver a message again and
// it could not be quarantined.
var errFinalDeliveryLost = errors.New("final delivery lost before quarantine")

// Consume validates the stream and consumer contracts, then pulls and handles
// messages until ctx is done. Shutdown waits for a held final delivery (see
// apply). It returns an error when a contract cannot be loaded or does not
// match, or when a final delivery is lost; broker interruptions are retried
// with backoff.
func (c *Conn) Consume(ctx context.Context, stream StreamContract, consumer ConsumerContract, h Handler, opts ConsumeOptions) error {
	jsStream, err := c.CheckStream(ctx, stream)
	if err != nil {
		return err
	}
	jsConsumer, err := checkConsumer(ctx, jsStream, consumer)
	if err != nil {
		return err
	}
	if opts.RetryDelay == nil {
		opts.RetryDelay = defaultRetryDelay
	}
	batch := max(opts.Batch, 1)
	if consumer.MaxRequestBatch > 0 {
		batch = min(batch, consumer.MaxRequestBatch)
	}
	if opts.Sample != nil {
		go sample(ctx, jsStream, jsConsumer, opts.Sample)
	}
	loop := consumeLoop{consumer: consumer, handler: h, opts: opts}
	backoff := time.Second
	for ctx.Err() == nil {
		if err := loop.pull(ctx, jsConsumer, batch); err != nil {
			if errors.Is(err, errFinalDeliveryLost) {
				return err
			}
			if ctx.Err() != nil {
				break
			}
			log.Warn().Err(err).Str("consumer", consumer.Durable).Dur("retry_in", backoff).Msg("jetstream pull failed")
			if !sleep(ctx, backoff) {
				break
			}
			backoff = min(backoff*2, maxBackoff)
			continue
		}
		backoff = time.Second
	}
	return nil
}

type consumeLoop struct {
	consumer ConsumerContract
	handler  Handler
	opts     ConsumeOptions
}

func (l consumeLoop) pull(ctx context.Context, consumer natsjs.Consumer, batch int) error {
	msgs, err := consumer.Fetch(batch, natsjs.FetchMaxWait(fetchWait))
	if err != nil {
		return fmt.Errorf("fetch: %w", err)
	}
	for msg := range msgs.Messages() {
		if err := l.deliver(ctx, msg); err != nil {
			return err
		}
	}
	if err := msgs.Error(); err != nil {
		return fmt.Errorf("fetch batch: %w", err)
	}
	return nil
}

// deliver applies the handler's outcome. Failures to ack or nak are logged:
// the broker redelivers the message after AckWait. Only a lost final
// delivery is returned.
func (l consumeLoop) deliver(ctx context.Context, raw natsjs.Msg) error {
	meta, err := raw.Metadata()
	if err != nil {
		log.Warn().Err(err).Str("consumer", l.consumer.Durable).Msg("jetstream delivery without metadata")
		return nil
	}
	msg := Message{Subject: raw.Subject(), Data: raw.Data(), Sequence: meta.Sequence.Stream, Delivered: meta.NumDelivered, msg: raw}
	outcome := l.handle(ctx, msg)
	final := l.consumer.MaxDeliver > 0 && meta.NumDelivered >= uint64(l.consumer.MaxDeliver)
	if outcome.Kind == Retry && final {
		outcome = Poisoned("retries exhausted: " + outcome.Reason)
	}
	if err := l.apply(ctx, msg, outcome, final); err != nil {
		if errors.Is(err, errFinalDeliveryLost) {
			return fmt.Errorf("consumer %s stream sequence %d: %w", l.consumer.Durable, msg.Sequence, err)
		}
		log.Warn().Err(err).Str("consumer", l.consumer.Durable).Uint64("stream_sequence", msg.Sequence).Msg("jetstream outcome not applied")
		return nil
	}
	if l.opts.Observe != nil {
		l.opts.Observe(msg, outcome)
	}
	return nil
}

func (l consumeLoop) handle(ctx context.Context, msg Message) (outcome Outcome) {
	defer func() {
		if recovered := recover(); recovered != nil {
			outcome = Retried(fmt.Sprintf("handler panic: %v", recovered))
		}
	}()
	return l.handler.Handle(ctx, msg)
}

func (l consumeLoop) apply(ctx context.Context, msg Message, outcome Outcome, final bool) error {
	switch outcome.Kind {
	case Ack:
		return msg.msg.DoubleAck(ctx)
	case Retry:
		return msg.msg.NakWithDelay(l.opts.RetryDelay(msg.Delivered))
	case Poison:
		if err := l.handler.Quarantine(ctx, msg, outcome.Reason); err != nil {
			if !final {
				return errors.Join(fmt.Errorf("quarantine: %w", err), msg.msg.NakWithDelay(l.opts.RetryDelay(msg.Delivered)))
			}
			// The broker never redelivers after the final delivery, so a nak
			// would lose the message. Hold it until the quarantine lands.
			if err := l.holdUntilQuarantined(ctx, msg, outcome.Reason); err != nil {
				return err
			}
		}
		return msg.msg.Term()
	default:
		return fmt.Errorf("unknown outcome kind %d", outcome.Kind)
	}
}

// holdUntilQuarantined extends a final delivery until its quarantine lands.
// Cancellation does not end the hold, so shutdown waits for it. Extending
// fails while the client reconnects; only a closed connection, which can no
// longer keep the message, ends the hold.
func (l consumeLoop) holdUntilQuarantined(ctx context.Context, msg Message, reason string) error {
	ctx = context.WithoutCancel(ctx)
	delay := time.Second
	for {
		if err := msg.InProgress(); errors.Is(err, nats.ErrConnectionClosed) {
			return fmt.Errorf("%w: %w", errFinalDeliveryLost, err)
		}
		time.Sleep(delay)
		if err := l.handler.Quarantine(ctx, msg, reason); err == nil {
			return nil
		}
		delay = min(delay*2, maxHoldDelay)
	}
}

func sample(ctx context.Context, stream natsjs.Stream, consumer natsjs.Consumer, report func(Sample)) {
	ticker := time.NewTicker(sampleInterval)
	defer ticker.Stop()
	for {
		infoCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		consumerInfo, consumerErr := consumer.Info(infoCtx)
		streamInfo, streamErr := stream.Info(infoCtx)
		cancel()
		if consumerErr == nil && streamErr == nil {
			report(Sample{
				Pending:        consumerInfo.NumPending,
				AckPending:     consumerInfo.NumAckPending,
				StreamBytes:    streamInfo.State.Bytes,
				StreamMaxBytes: streamInfo.Config.MaxBytes,
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func defaultRetryDelay(delivered uint64) time.Duration {
	switch {
	case delivered <= 1:
		return 5 * time.Second
	case delivered == 2:
		return 30 * time.Second
	case delivered == 3:
		return 2 * time.Minute
	default:
		return 5 * time.Minute
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
