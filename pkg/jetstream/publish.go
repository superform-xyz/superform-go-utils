package jetstream

import (
	"context"
	"errors"
	"fmt"

	"github.com/nats-io/nats.go"
	natsjs "github.com/nats-io/nats.go/jetstream"
)

var (
	// ErrWrongLastSequence means the subject's latest message is not the one
	// the publisher expected: another publish landed first.
	ErrWrongLastSequence = errors.New("jetstream subject moved past the expected sequence")
	// ErrMessageNotFound means the subject holds no message.
	ErrMessageNotFound = errors.New("jetstream message not found")
)

type publishOptions struct {
	lastSubjectSeq *uint64
}

// PublishOption adjusts a single publish.
type PublishOption func(*publishOptions)

// ExpectLastSubjectSequence makes the broker reject the publish with
// ErrWrongLastSequence unless seq is the stream sequence of the subject's
// latest message (0: the subject is empty). On a stream that keeps one
// message per subject, this stops a slow or retried publish of an older
// value from replacing a newer one.
//
// Deduplication and the fence run in a different order by replication: a
// single-replica stream checks the fence first, so a retry of a publish it
// already stored fails with ErrWrongLastSequence; a replicated stream
// acknowledges the duplicate. Callers handle both by comparing LastMessage's
// MsgID with their own after ErrWrongLastSequence.
func ExpectLastSubjectSequence(seq uint64) PublishOption {
	return func(o *publishOptions) { o.lastSubjectSeq = &seq }
}

// Publish stores payload on subject in stream exactly once per msgID within
// the stream's duplicate window and returns its stream sequence. A duplicate
// returns the sequence of the original message.
func (c *Conn) Publish(ctx context.Context, stream, subject, msgID string, payload []byte, opts ...PublishOption) (uint64, error) {
	if subject == "" || msgID == "" || len(payload) == 0 {
		return 0, errors.New("publish needs a subject, a message ID and a payload")
	}
	var o publishOptions
	for _, opt := range opts {
		opt(&o)
	}
	jsOpts := []natsjs.PublishOpt{natsjs.WithMsgID(msgID), natsjs.WithExpectStream(stream)}
	if o.lastSubjectSeq != nil {
		jsOpts = append(jsOpts, natsjs.WithExpectLastSequencePerSubject(*o.lastSubjectSeq))
	}
	ack, err := c.js.PublishMsg(ctx, &nats.Msg{Subject: subject, Data: payload}, jsOpts...)
	if err != nil {
		var apiErr *natsjs.APIError
		// Replicated streams report the conflict with their own code.
		if errors.As(err, &apiErr) && (apiErr.ErrorCode == natsjs.JSErrCodeStreamWrongLastSequence ||
			apiErr.ErrorCode == natsjs.JSErrCodeStreamWrongLastSequenceConstant) {
			return 0, fmt.Errorf("publish %s to %s: %w", msgID, subject, ErrWrongLastSequence)
		}
		return 0, fmt.Errorf("publish %s to %s: %w", msgID, subject, err)
	}
	if ack.Stream != stream {
		return 0, fmt.Errorf("publish %s landed in stream %s, want %s", msgID, ack.Stream, stream)
	}
	return ack.Sequence, nil
}

// StoredMessage is a message as the stream retains it.
type StoredMessage struct {
	Sequence uint64
	MsgID    string
	Data     []byte
}

// LastMessage returns the latest message stored on subject, or
// ErrMessageNotFound.
func (c *Conn) LastMessage(ctx context.Context, stream, subject string) (*StoredMessage, error) {
	s, err := c.js.Stream(ctx, stream)
	if err != nil {
		return nil, fmt.Errorf("load stream %s: %w", stream, err)
	}
	msg, err := s.GetLastMsgForSubject(ctx, subject)
	if errors.Is(err, natsjs.ErrMsgNotFound) {
		return nil, fmt.Errorf("last message on %s: %w", subject, ErrMessageNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("last message on %s: %w", subject, err)
	}
	return &StoredMessage{Sequence: msg.Sequence, MsgID: msg.Header.Get(nats.MsgIdHdr), Data: msg.Data}, nil
}
