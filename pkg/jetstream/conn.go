// Package jetstream connects to Terraform-provisioned NATS JetStream brokers,
// validates their stream and consumer contracts, publishes with
// deduplication and ordering fences, and runs durable pull consumers.
//
// Applications never create or alter streams or consumers: Terraform owns
// them, and this package only checks that what exists matches the contract
// the application relies on.
package jetstream

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/url"
	"time"

	"github.com/nats-io/nats.go"
	natsjs "github.com/nats-io/nats.go/jetstream"
	"github.com/nats-io/nkeys"
)

// Config locates a broker. Credentials hold the decorated JWT and nkey seed
// (the contents of a .creds file) and are never serialised.
type Config struct {
	Address     string
	Credentials string `json:"-" yaml:"-"`
	RootCAPEM   string
}

// Conn is one broker connection with its JetStream context.
type Conn struct {
	nc *nats.Conn
	js natsjs.JetStream
}

// Connect dials a tls:// broker with in-memory credentials. name identifies
// the client to the broker and labels errors; it never carries secrets.
func Connect(cfg Config, name string, opts ...nats.Option) (*Conn, error) {
	u, err := url.Parse(cfg.Address)
	if err != nil || u.Scheme != "tls" || u.Hostname() == "" || u.User != nil {
		return nil, fmt.Errorf("%s requires a tls:// endpoint without embedded credentials", name)
	}
	key, err := nkeys.ParseDecoratedNKey([]byte(cfg.Credentials))
	if err != nil {
		return nil, fmt.Errorf("invalid %s credentials", name)
	}
	key.Wipe()
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if cfg.RootCAPEM != "" {
		roots, err := x509.SystemCertPool()
		if err != nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM([]byte(cfg.RootCAPEM)) {
			return nil, fmt.Errorf("invalid %s CA certificate", name)
		}
		tlsConfig.RootCAs = roots
	}
	all := append([]nats.Option{
		nats.UserCredentialBytes([]byte(cfg.Credentials)),
		nats.Secure(tlsConfig),
	}, opts...)
	return dial(cfg.Address, name, all...)
}

// dial applies the connection policy shared by every client.
func dial(address, name string, opts ...nats.Option) (*Conn, error) {
	all := append([]nats.Option{
		nats.Name(name),
		nats.Timeout(5 * time.Second),
		nats.ReconnectWait(time.Second),
		nats.MaxReconnects(-1),
		nats.ReconnectBufSize(-1),
		nats.DrainTimeout(5 * time.Second),
		// The broker is one PrivateLink hostname. INFO arrives before the TLS
		// handshake, so a server URL it advertises could be injected and
		// would receive this client's credentials on a later reconnect.
		nats.IgnoreDiscoveredServers(),
	}, opts...)
	nc, err := nats.Connect(address, all...)
	if err != nil {
		return nil, fmt.Errorf("%s connection failed: %w", name, err)
	}
	js, err := natsjs.New(nc)
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("create %s JetStream context: %w", name, err)
	}
	return &Conn{nc: nc, js: js}, nil
}

// Close drains pending publishes and subscriptions, then closes.
func (c *Conn) Close() error {
	if err := c.nc.Drain(); err != nil {
		return fmt.Errorf("drain JetStream connection: %w", err)
	}
	return nil
}
