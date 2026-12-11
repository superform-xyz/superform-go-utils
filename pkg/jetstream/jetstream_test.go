package jetstream

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	natsjs "github.com/nats-io/nats.go/jetstream"
	"github.com/nats-io/nkeys"
	"github.com/stretchr/testify/require"
)

const (
	testStream  = "TEST_V1"
	testFilter  = "test.v1.>"
	testDurable = "test-consumer-v1"
)

var testStreamContract = StreamContract{
	Name: testStream, Subjects: []string{testFilter}, MaxMsgSize: 1 << 10,
	MaxMsgsPerSubject: 1, Duplicates: 10 * time.Minute,
}

func runServer(t *testing.T, opts ...nats.Option) *Conn {
	t.Helper()
	s, err := server.NewServer(&server.Options{Port: -1, JetStream: true, StoreDir: t.TempDir(), NoLog: true, NoSigs: true})
	require.NoError(t, err)
	go s.Start()
	require.True(t, s.ReadyForConnections(10*time.Second), "nats-server not ready")
	t.Cleanup(func() { s.Shutdown(); s.WaitForShutdown() })
	conn, err := dial(s.ClientURL(), "test", opts...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func createStream(t *testing.T, conn *Conn, maxBytes int64) natsjs.Stream {
	t.Helper()
	stream, err := conn.js.CreateStream(t.Context(), natsjs.StreamConfig{
		Name: testStream, Subjects: []string{testFilter}, Retention: natsjs.LimitsPolicy,
		Storage: natsjs.FileStorage, Discard: natsjs.DiscardNew, MaxBytes: maxBytes,
		MaxMsgSize: 1 << 10, MaxMsgsPerSubject: 1, Duplicates: 10 * time.Minute, Replicas: 1,
	})
	require.NoError(t, err)
	return stream
}

func createConsumer(t *testing.T, stream natsjs.Stream, maxDeliver int) ConsumerContract {
	t.Helper()
	contract := ConsumerContract{
		Durable: testDurable, FilterSubject: testFilter, AckWait: 30 * time.Second,
		MaxDeliver: maxDeliver, MaxAckPending: 16, MaxRequestBatch: 10,
	}
	_, err := stream.CreateOrUpdateConsumer(t.Context(), natsjs.ConsumerConfig{
		Durable: testDurable, AckPolicy: natsjs.AckExplicitPolicy, DeliverPolicy: natsjs.DeliverAllPolicy,
		FilterSubject: testFilter, AckWait: contract.AckWait, MaxDeliver: maxDeliver,
		MaxAckPending: contract.MaxAckPending, MaxRequestBatch: contract.MaxRequestBatch,
	})
	require.NoError(t, err)
	return contract
}

func testCredentials(t *testing.T) string {
	t.Helper()
	account, err := nkeys.CreateAccount()
	require.NoError(t, err)
	user, err := nkeys.CreateUser()
	require.NoError(t, err)
	userPub, err := user.PublicKey()
	require.NoError(t, err)
	token, err := jwt.NewUserClaims(userPub).Encode(account)
	require.NoError(t, err)
	seed, err := user.Seed()
	require.NoError(t, err)
	creds, err := jwt.FormatUserConfig(token, seed)
	require.NoError(t, err)
	return string(creds)
}

func TestConnectRejectsUnsafeConfig(t *testing.T) {
	creds := testCredentials(t)
	for name, cfg := range map[string]Config{
		"plaintext address":    {Address: "nats://broker:4222", Credentials: creds},
		"embedded credentials": {Address: "tls://user:pass@broker:4222", Credentials: creds},
		"missing credentials":  {Address: "tls://broker:4222"},
		"invalid CA":           {Address: "tls://broker:4222", Credentials: creds, RootCAPEM: "not a certificate"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Connect(cfg, "test")
			require.Error(t, err)
			require.NotContains(t, err.Error(), creds)
		})
	}
}

func TestValidateStream(t *testing.T) {
	valid := natsjs.StreamConfig{
		Name: testStream, Subjects: []string{testFilter}, Retention: natsjs.LimitsPolicy,
		Storage: natsjs.FileStorage, Discard: natsjs.DiscardNew, MaxBytes: 1 << 20, MaxMsgSize: 1 << 10,
		MaxMsgsPerSubject: 1, MaxMsgs: -1, Duplicates: 10 * time.Minute, Replicas: 3,
	}
	require.NoError(t, ValidateStream(valid, testStreamContract))

	unlimited := valid
	unlimited.MaxMsgsPerSubject = -1
	keepAll := testStreamContract
	keepAll.MaxMsgsPerSubject = 0
	require.NoError(t, ValidateStream(unlimited, keepAll), "-1 and 0 both mean every message is kept")

	for name, mutate := range map[string]func(*natsjs.StreamConfig){
		"work queue":              func(c *natsjs.StreamConfig) { c.Retention = natsjs.WorkQueuePolicy },
		"memory storage":          func(c *natsjs.StreamConfig) { c.Storage = natsjs.MemoryStorage },
		"discard old":             func(c *natsjs.StreamConfig) { c.Discard = natsjs.DiscardOld },
		"discard new per subject": func(c *natsjs.StreamConfig) { c.DiscardNewPerSubject = true },
		"max age":                 func(c *natsjs.StreamConfig) { c.MaxAge = time.Hour },
		"message size":            func(c *natsjs.StreamConfig) { c.MaxMsgSize = 1 << 11 },
		"no byte limit":           func(c *natsjs.StreamConfig) { c.MaxBytes = -1 },
		"replicas":                func(c *natsjs.StreamConfig) { c.Replicas = 2 },
		"duplicate window":        func(c *natsjs.StreamConfig) { c.Duplicates = time.Minute },
		"message count limit":     func(c *natsjs.StreamConfig) { c.MaxMsgs = 10 },
		"keeps every message":     func(c *natsjs.StreamConfig) { c.MaxMsgsPerSubject = -1 },
		"subjects":                func(c *natsjs.StreamConfig) { c.Subjects = []string{"other.>"} },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := valid
			mutate(&cfg)
			require.ErrorIs(t, ValidateStream(cfg, testStreamContract), ErrContractMismatch)
		})
	}
}

func TestValidateConsumer(t *testing.T) {
	want := ConsumerContract{
		Durable: testDurable, FilterSubject: testFilter, AckWait: 30 * time.Second,
		MaxDeliver: -1, MaxAckPending: 128, MaxRequestBatch: 100,
	}
	valid := natsjs.ConsumerConfig{
		Durable: testDurable, AckPolicy: natsjs.AckExplicitPolicy, DeliverPolicy: natsjs.DeliverAllPolicy,
		FilterSubject: testFilter, AckWait: 30 * time.Second, MaxDeliver: -1, MaxAckPending: 64, MaxRequestBatch: 100,
	}
	require.NoError(t, validateConsumer(valid, want))

	filters := valid
	filters.FilterSubject, filters.FilterSubjects = "", []string{testFilter}
	require.NoError(t, validateConsumer(filters, want))

	for name, mutate := range map[string]func(*natsjs.ConsumerConfig){
		"durable":            func(c *natsjs.ConsumerConfig) { c.Durable = "other" },
		"ack none":           func(c *natsjs.ConsumerConfig) { c.AckPolicy = natsjs.AckNonePolicy },
		"filter":             func(c *natsjs.ConsumerConfig) { c.FilterSubject = "other.>" },
		"deliver new":        func(c *natsjs.ConsumerConfig) { c.DeliverPolicy = natsjs.DeliverNewPolicy },
		"ack wait":           func(c *natsjs.ConsumerConfig) { c.AckWait = time.Minute },
		"max deliver":        func(c *natsjs.ConsumerConfig) { c.MaxDeliver = 10 },
		"ack pending above":  func(c *natsjs.ConsumerConfig) { c.MaxAckPending = 256 },
		"ack pending zero":   func(c *natsjs.ConsumerConfig) { c.MaxAckPending = 0 },
		"backoff":            func(c *natsjs.ConsumerConfig) { c.BackOff = []time.Duration{time.Second} },
		"inactive threshold": func(c *natsjs.ConsumerConfig) { c.InactiveThreshold = time.Hour },
		"request batch":      func(c *natsjs.ConsumerConfig) { c.MaxRequestBatch = 500 },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := valid
			mutate(&cfg)
			require.ErrorIs(t, validateConsumer(cfg, want), ErrContractMismatch)
		})
	}
}

func TestPublishKeepsOnlyTheExpectedLatestMessage(t *testing.T) {
	conn := runServer(t)
	createStream(t, conn, 1<<20)
	ctx := t.Context()
	_, err := conn.CheckStream(ctx, testStreamContract)
	require.NoError(t, err)

	const subject = "test.v1.a"
	seq1, err := conn.Publish(ctx, testStream, subject, "a:1", []byte("r1"), ExpectLastSubjectSequence(0))
	require.NoError(t, err)
	seq2, err := conn.Publish(ctx, testStream, subject, "a:2", []byte("r2"), ExpectLastSubjectSequence(seq1))
	require.NoError(t, err)

	_, err = conn.Publish(ctx, testStream, subject, "a:1-retry", []byte("r1"), ExpectLastSubjectSequence(seq1))
	require.ErrorIs(t, err, ErrWrongLastSequence, "a late publish of an older value must not replace the newer one")
	_, err = conn.Publish(ctx, testStream, subject, "a:3", []byte("r3"), ExpectLastSubjectSequence(0))
	require.ErrorIs(t, err, ErrWrongLastSequence, "0 expects an empty subject")

	// A publisher that crashed after the broker stored "a:2" but before it
	// recorded seq2 retries with the old fence. The fence wins over
	// deduplication, so the publisher recognises its own message by ID.
	_, err = conn.Publish(ctx, testStream, subject, "a:2", []byte("r2"), ExpectLastSubjectSequence(seq1))
	require.ErrorIs(t, err, ErrWrongLastSequence)
	last, err := conn.LastMessage(ctx, testStream, subject)
	require.NoError(t, err)
	require.Equal(t, StoredMessage{Sequence: seq2, MsgID: "a:2", Data: []byte("r2")}, *last)

	dup, err := conn.Publish(ctx, testStream, subject, "a:2", []byte("r2"))
	require.NoError(t, err, "without a fence a duplicate is acknowledged")
	require.Equal(t, seq2, dup)

	_, err = conn.LastMessage(ctx, testStream, "test.v1.missing")
	require.ErrorIs(t, err, ErrMessageNotFound)
}

func TestFullStreamAcceptsOnlyNoLargerReplacements(t *testing.T) {
	conn := runServer(t)
	createStream(t, conn, 1<<10)
	ctx := t.Context()

	published := 0
	for ; ; published++ {
		id := strconv.Itoa(published)
		if _, err := conn.Publish(ctx, testStream, "test.v1.s"+id, "s"+id, make([]byte, 200)); err != nil {
			require.ErrorContains(t, err, "maximum bytes")
			break
		}
	}
	require.Positive(t, published)

	_, err := conn.Publish(ctx, testStream, "test.v1.s0", "s0:2", make([]byte, 190))
	require.NoError(t, err, "a replacement that is not larger fits in a full stream")
	_, err = conn.Publish(ctx, testStream, "test.v1.s0", "s0:3", make([]byte, 400))
	require.ErrorContains(t, err, "maximum bytes", "a larger replacement is rejected when the stream is full")
}

type recordingHandler struct {
	mu          sync.Mutex
	handle      func(Message) Outcome
	deliveries  []Message
	quarantined map[uint64]string
	fail        int
}

func (h *recordingHandler) Handle(_ context.Context, msg Message) Outcome {
	h.mu.Lock()
	h.deliveries = append(h.deliveries, msg)
	h.mu.Unlock()
	return h.handle(msg)
}

func (h *recordingHandler) Quarantine(_ context.Context, msg Message, reason string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.fail > 0 {
		h.fail--
		return errors.New("quarantine store unavailable")
	}
	if h.quarantined == nil {
		h.quarantined = make(map[uint64]string)
	}
	h.quarantined[msg.Sequence] = reason
	return nil
}

func (h *recordingHandler) snapshot() ([]Message, map[uint64]string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.deliveries), maps.Clone(h.quarantined)
}

func consume(t *testing.T, conn *Conn, consumer ConsumerContract, h Handler) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- conn.Consume(ctx, testStreamContract, consumer, h, ConsumeOptions{
			Batch:      10,
			RetryDelay: func(uint64) time.Duration { return 20 * time.Millisecond },
		})
	}()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})
}

func TestConsumeAppliesOutcomes(t *testing.T) {
	conn := runServer(t)
	stream := createStream(t, conn, 1<<20)
	consumer := createConsumer(t, stream, 3)
	ctx := t.Context()

	for _, subject := range []string{"test.v1.ack", "test.v1.retry", "test.v1.poison", "test.v1.exhaust", "test.v1.panic"} {
		_, err := conn.Publish(ctx, testStream, subject, subject, []byte(subject))
		require.NoError(t, err)
	}
	h := &recordingHandler{handle: func(msg Message) Outcome {
		switch msg.Subject {
		case "test.v1.retry":
			if msg.Delivered == 1 {
				return Retried("not yet")
			}
		case "test.v1.poison":
			return Poisoned("undecodable")
		case "test.v1.exhaust":
			return Retried("dependency down")
		case "test.v1.panic":
			if msg.Delivered == 1 {
				panic("boom")
			}
		}
		return Acked()
	}}
	consume(t, conn, consumer, h)

	require.Eventually(t, func() bool {
		deliveries, quarantined := h.snapshot()
		return len(deliveries) == 9 && len(quarantined) == 2
	}, 5*time.Second, 10*time.Millisecond)

	deliveries, quarantined := h.snapshot()
	counts := make(map[string]int)
	for _, d := range deliveries {
		counts[d.Subject]++
	}
	require.Equal(t, map[string]int{
		"test.v1.ack": 1, "test.v1.retry": 2, "test.v1.poison": 1, "test.v1.exhaust": 3, "test.v1.panic": 2,
	}, counts)
	require.ElementsMatch(t, []string{"undecodable", "retries exhausted: dependency down"}, []string{quarantined[3], quarantined[4]})

	require.Eventually(t, func() bool {
		info, err := stream.Info(ctx)
		require.NoError(t, err)
		consumerInfo, err := stream.Consumer(ctx, testDurable)
		require.NoError(t, err)
		return info.State.Msgs == 5 && consumerInfo.CachedInfo().NumAckPending == 0
	}, 5*time.Second, 50*time.Millisecond)
}

func TestConsumeHoldsFinalDeliveryUntilQuarantined(t *testing.T) {
	conn := runServer(t)
	stream := createStream(t, conn, 1<<20)
	consumer := createConsumer(t, stream, 1)
	_, err := conn.Publish(t.Context(), testStream, "test.v1.final", "final", []byte("x"))
	require.NoError(t, err)

	h := &recordingHandler{fail: 1, handle: func(Message) Outcome { return Retried("dependency down") }}
	consume(t, conn, consumer, h)

	require.Eventually(t, func() bool {
		_, quarantined := h.snapshot()
		return quarantined[1] == "retries exhausted: dependency down"
	}, 5*time.Second, 20*time.Millisecond)
	deliveries, _ := h.snapshot()
	require.Len(t, deliveries, 1)
}

func TestConsumeHoldsFinalDeliveryThroughShutdown(t *testing.T) {
	conn := runServer(t)
	stream := createStream(t, conn, 1<<20)
	consumer := createConsumer(t, stream, 1)
	_, err := conn.Publish(t.Context(), testStream, "test.v1.final", "final", []byte("x"))
	require.NoError(t, err)

	h := &recordingHandler{fail: 1, handle: func(Message) Outcome { return Retried("dependency down") }}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- conn.Consume(ctx, testStreamContract, consumer, h, ConsumeOptions{}) }()
	require.Eventually(t, func() bool {
		deliveries, _ := h.snapshot()
		return len(deliveries) == 1
	}, 5*time.Second, 10*time.Millisecond)

	cancel()
	require.NoError(t, <-done)
	_, quarantined := h.snapshot()
	require.Equal(t, "retries exhausted: dependency down", quarantined[1], "shutdown waits for the held quarantine")
}

func TestConsumeReportsALostFinalDelivery(t *testing.T) {
	conn := runServer(t)
	stream := createStream(t, conn, 1<<20)
	consumer := createConsumer(t, stream, 1)
	_, err := conn.Publish(t.Context(), testStream, "test.v1.final", "final", []byte("x"))
	require.NoError(t, err)

	h := &recordingHandler{fail: 100, handle: func(Message) Outcome { return Retried("dependency down") }}
	done := make(chan error, 1)
	go func() { done <- conn.Consume(t.Context(), testStreamContract, consumer, h, ConsumeOptions{}) }()
	require.Eventually(t, func() bool {
		deliveries, _ := h.snapshot()
		return len(deliveries) == 1
	}, 5*time.Second, 10*time.Millisecond)

	conn.nc.Close()
	select {
	case err := <-done:
		require.ErrorIs(t, err, errFinalDeliveryLost)
	case <-time.After(10 * time.Second):
		t.Fatal("Consume kept running after the held message could no longer be kept")
	}
}

func TestDialIgnoresDiscoveredServers(t *testing.T) {
	conn := runServer(t, func(opts *nats.Options) error {
		opts.IgnoreDiscoveredServers = false
		return nil
	})
	require.True(t, conn.nc.Opts.IgnoreDiscoveredServers)
}

func TestConsumeSkipsSupersededPendingMessage(t *testing.T) {
	conn := runServer(t)
	stream := createStream(t, conn, 1<<20)
	consumer := createConsumer(t, stream, -1)
	ctx := t.Context()
	_, err := conn.Publish(ctx, testStream, "test.v1.tx", "tx:1", []byte("r1"))
	require.NoError(t, err)

	published := make(chan struct{})
	h := &recordingHandler{handle: func(msg Message) Outcome {
		if string(msg.Data) == "r1" {
			_, err := conn.Publish(context.Background(), testStream, "test.v1.tx", "tx:2", []byte("r2"))
			if err == nil {
				close(published)
			}
			return Retried("dependency down")
		}
		return Acked()
	}}
	consume(t, conn, consumer, h)

	<-published
	require.Eventually(t, func() bool {
		deliveries, _ := h.snapshot()
		return len(deliveries) == 2
	}, 5*time.Second, 10*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	deliveries, _ := h.snapshot()
	require.Len(t, deliveries, 2, "the replaced revision is never redelivered")
	require.Equal(t, "r2", string(deliveries[1].Data))
}

func TestConsumeRejectsContractMismatch(t *testing.T) {
	conn := runServer(t)
	stream := createStream(t, conn, 1<<20)
	consumer := createConsumer(t, stream, -1)

	wrong := testStreamContract
	wrong.MaxAge = time.Hour
	err := conn.Consume(t.Context(), wrong, consumer, &recordingHandler{}, ConsumeOptions{})
	require.ErrorIs(t, err, ErrContractMismatch)

	consumer.MaxDeliver = 10
	err = conn.Consume(t.Context(), testStreamContract, consumer, &recordingHandler{}, ConsumeOptions{})
	require.ErrorIs(t, err, ErrContractMismatch)
}
