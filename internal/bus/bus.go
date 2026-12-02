// Package bus embeds a NATS server with JetStream inside the Outpost daemon to
// give every managed app a durable pub/sub event bus using CloudEvents 1.0.
package bus

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// Environment variables injected into every managed app when the bus is running.
const (
	EnvURL   = "OUTPOST_BUS_URL"
	EnvCreds = "OUTPOST_BUS_CREDS"
	EnvApp   = "OUTPOST_APP"
)

// JetStream stream names.
const (
	// StreamEvents holds all app events on outpost.<app>.<object>.<action>[...].
	StreamEvents = "OUTPOST"
	// StreamDLQ holds dead-lettered events on outpost.dlq.<app>.
	StreamDLQ = "OUTPOST_DLQ"
)

// DefaultRetention is 7 days, per the event bus spec.
const DefaultRetention = 7 * 24 * time.Hour

// DefaultMaxDeliver is 5 failed deliveries before an event moves to the DLQ.
const DefaultMaxDeliver = 5

// DefaultAckWait is how long a consumer has to ack a delivered message.
const DefaultAckWait = 30 * time.Second

// DefaultDuplicateWindow is the JetStream publisher-side deduplication window.
const DefaultDuplicateWindow = 2 * time.Minute

// AppDecl declares an app's bus subscriptions for credential minting and
// durable consumer provisioning.
type AppDecl struct {
	Name       string
	Publishes  []string
	Subscribes []string
}

// Options configures the embedded event bus.
type Options struct {
	// DataDir is where JetStream storage, NKey seeds, and app .creds files live.
	DataDir string
	// Listen is host:port for NATS client connections (default 127.0.0.1:47904).
	// Use "127.0.0.1:0" or ":0" for an ephemeral port in tests.
	Listen string
	// Retention is how long streams retain events (default 7 days).
	Retention time.Duration
	// MaxDeliver is how many failed deliveries move an event to the DLQ (default 5).
	MaxDeliver int
	// AckWait is how long consumers have to ack an event before redelivery (default 30s).
	AckWait time.Duration
	// Logf receives operational log lines.
	Logf func(format string, v ...any)
}

type appState struct {
	pubKey     string
	credsPath  string
	subscribes []string
	rev        string
}

// Service owns the embedded NATS server, JetStream streams, per-app credentials,
// durable consumers, and dead-letter router. It is safe for concurrent use.
type Service struct {
	dataDir    string
	credsDir   string
	retention  time.Duration
	maxDeliver int
	ackWait    time.Duration
	logf       func(format string, v ...any)

	auth     *authMaterial
	resolver *server.MemAccResolver
	ns       *server.Server
	url      string
	nc       *nats.Conn
	js       jetstream.JetStream

	mu       sync.Mutex
	apps     map[string]*appState
	dlqSub   *nats.Subscription
	dlqStop  context.CancelFunc
	dlqWg    sync.WaitGroup
	closed   bool
	closeErr error
}

// Open starts the embedded NATS server with JetStream, initializes the OUTPOST
// and OUTPOST_DLQ streams, and starts the dead-letter advisory router.
func Open(opts Options) (*Service, error) {
	if opts.DataDir == "" {
		return nil, errors.New("bus: DataDir is required")
	}
	listen := opts.Listen
	if listen == "" {
		listen = "127.0.0.1:47904"
	}
	host, portStr, err := net.SplitHostPort(listen)
	if err != nil {
		return nil, fmt.Errorf("bus: invalid listen address %q: %w", listen, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return nil, fmt.Errorf("bus: invalid port %q: %w", portStr, err)
	}
	if port == 0 {
		port = server.RANDOM_PORT
	}
	retention := opts.Retention
	if retention <= 0 {
		retention = DefaultRetention
	}
	maxDeliver := opts.MaxDeliver
	if maxDeliver <= 0 {
		maxDeliver = DefaultMaxDeliver
	}
	ackWait := opts.AckWait
	if ackWait <= 0 {
		ackWait = DefaultAckWait
	}
	logf := opts.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}

	auth, err := loadOrCreateKeys(opts.DataDir)
	if err != nil {
		return nil, fmt.Errorf("bus: %w", err)
	}
	credsDir := filepath.Join(opts.DataDir, "creds")
	if err := os.MkdirAll(credsDir, 0o700); err != nil {
		return nil, fmt.Errorf("bus: create creds dir: %w", err)
	}
	jsDir := filepath.Join(opts.DataDir, "jetstream")
	if err := os.MkdirAll(jsDir, 0o700); err != nil {
		return nil, fmt.Errorf("bus: create jetstream dir: %w", err)
	}

	resolver := &server.MemAccResolver{}
	if err := resolver.Store(auth.sysPub, auth.sysJWT); err != nil {
		return nil, fmt.Errorf("bus: store sys account: %w", err)
	}
	if err := resolver.Store(auth.acctPub, auth.acctJWT); err != nil {
		return nil, fmt.Errorf("bus: store outpost account: %w", err)
	}

	sopts := &server.Options{
		ServerName:       "outpost-bus",
		Host:             host,
		Port:             port,
		JetStream:        true,
		StoreDir:         jsDir,
		TrustedOperators: []*jwt.OperatorClaims{auth.opClaims},
		AccountResolver:  resolver,
		SystemAccount:    auth.sysPub,
		NoSigs:           true,
		NoLog:            true,
	}
	ns, err := server.NewServer(sopts)
	if err != nil {
		return nil, fmt.Errorf("bus: init nats server: %w", err)
	}
	go ns.Start()
	if !ns.ReadyForConnections(10 * time.Second) {
		ns.Shutdown()
		return nil, errors.New("bus: embedded NATS server did not become ready in time")
	}

	clientURL := ns.ClientURL()
	nc, err := nats.Connect(clientURL,
		nats.UserJWTAndSeed(auth.adminJWT, auth.adminSeed),
		nats.Name("outpost-admin"),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(250*time.Millisecond),
	)
	if err != nil {
		ns.Shutdown()
		return nil, fmt.Errorf("bus: connect admin client: %w", err)
	}
	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		ns.Shutdown()
		return nil, fmt.Errorf("bus: init jetstream client: %w", err)
	}

	s := &Service{
		dataDir:    opts.DataDir,
		credsDir:   credsDir,
		retention:  retention,
		maxDeliver: maxDeliver,
		ackWait:    ackWait,
		logf:       logf,
		auth:       auth,
		resolver:   resolver,
		ns:         ns,
		url:        clientURL,
		nc:         nc,
		js:         js,
		apps:       make(map[string]*appState),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.ensureStreams(ctx); err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("bus: ensure streams: %w", err)
	}
	if err := s.startDLQRouter(); err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("bus: start dlq router: %w", err)
	}
	return s, nil
}

func (s *Service) ensureStreams(ctx context.Context) error {
	// App events use outpost.<app>.<object>.<action> (4+ tokens), while the DLQ
	// uses outpost.dlq.<app> (3 tokens). Matching 4-6 token subjects keeps the
	// two streams completely disjoint in JetStream.
	eventsCfg := jetstream.StreamConfig{
		Name:        StreamEvents,
		Description: "Outpost CloudEvents bus",
		Subjects: []string{
			"outpost.*.*.*",
			"outpost.*.*.*.*",
			"outpost.*.*.*.*.*",
		},
		Storage:    jetstream.FileStorage,
		Retention:  jetstream.LimitsPolicy,
		MaxAge:     s.retention,
		Duplicates: DefaultDuplicateWindow,
	}
	if _, err := s.js.CreateOrUpdateStream(ctx, eventsCfg); err != nil {
		return fmt.Errorf("stream %s: %w", StreamEvents, err)
	}

	dlqCfg := jetstream.StreamConfig{
		Name:        StreamDLQ,
		Description: "Outpost dead-letter events",
		Subjects:    []string{"outpost.dlq.*"},
		Storage:     jetstream.FileStorage,
		Retention:   jetstream.LimitsPolicy,
		MaxAge:      s.retention,
	}
	if _, err := s.js.CreateOrUpdateStream(ctx, dlqCfg); err != nil {
		return fmt.Errorf("stream %s: %w", StreamDLQ, err)
	}
	return nil
}

// URL is the NATS connection URL apps receive in OUTPOST_BUS_URL.
func (s *Service) URL() string { return s.url }

// AdminConn returns the daemon's internal NATS connection for built-in
// subscribers such as the notification service.
func (s *Service) AdminConn() *nats.Conn { return s.nc }

// JetStream returns the daemon's internal JetStream handle.
func (s *Service) JetStream() jetstream.JetStream { return s.js }

// Close stops the DLQ router, closes the internal NATS client, and shuts down
// the embedded NATS server cleanly.
func (s *Service) Close() error {
	s.mu.Lock()
	if s.closed {
		err := s.closeErr
		s.mu.Unlock()
		return err
	}
	s.closed = true
	dlqSub := s.dlqSub
	dlqStop := s.dlqStop
	s.mu.Unlock()

	if dlqStop != nil {
		dlqStop()
	}
	if dlqSub != nil {
		_ = dlqSub.Unsubscribe() // shutting down
	}
	s.dlqWg.Wait()

	if s.nc != nil {
		s.nc.Close()
	}
	if s.ns != nil {
		s.ns.Shutdown()
		s.ns.WaitForShutdown()
	}
	return nil
}

// SyncApps reconciles per-app NATS credentials and durable JetStream consumers
// to match the declared app manifests. Apps removed from decls have their old
// user keys revoked and creds files removed.
func (s *Service) SyncApps(ctx context.Context, decls []AppDecl) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("bus: service is closed")
	}

	active := make(map[string]bool, len(decls))
	for _, d := range decls {
		if d.Name == "" {
			continue
		}
		active[d.Name] = true
		if err := s.ensureAppLocked(ctx, d.Name, d.Subscribes); err != nil {
			return err
		}
	}

	// Revoke credentials for apps that are no longer declared.
	for name, st := range s.apps {
		if active[name] {
			continue
		}
		if err := s.revokePubKeyLocked(st.pubKey); err != nil {
			s.logf("bus: revoke removed app %s: %v", name, err)
		}
		_ = os.Remove(st.credsPath) // best effort cleanup
		delete(s.apps, name)
	}
	return nil
}

// EnsureApp ensures credentials and durable consumers exist for a single app.
func (s *Service) EnsureApp(ctx context.Context, app string, subscribes []string) (credsPath string, rev string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", "", errors.New("bus: service is closed")
	}
	if err := s.ensureAppLocked(ctx, app, subscribes); err != nil {
		return "", "", err
	}
	st := s.apps[app]
	return st.credsPath, st.rev, nil
}

// Resolve returns the OUTPOST_BUS_URL, OUTPOST_BUS_CREDS, and OUTPOST_APP
// environment variables for service, matching supervisor.Secrets.Resolve.
// If SyncApps hasn't seen service yet, it provisions default publish-only creds.
func (s *Service) Resolve(service string) (map[string]string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ""
	}
	st, ok := s.apps[service]
	if !ok {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.ensureAppLocked(ctx, service, nil); err != nil {
			s.logf("bus: provision creds for %s: %v", service, err)
			return nil, ""
		}
		st = s.apps[service]
	}
	return map[string]string{
		EnvURL:   s.url,
		EnvCreds: st.credsPath,
		EnvApp:   service,
	}, st.rev
}

// EnsureInternalConsumer creates or updates a durable pull consumer on OUTPOST
// for an internal Outpost component (such as the shared push notification
// service), returning the consumer handle.
func (s *Service) EnsureInternalConsumer(ctx context.Context, owner, consumerName, filterSubject string) (jetstream.Consumer, error) {
	return s.js.CreateOrUpdateConsumer(ctx, StreamEvents, jetstream.ConsumerConfig{
		Name:          consumerName,
		Durable:       consumerName,
		Description:   consumerDescription(owner, filterSubject),
		FilterSubject: filterSubject,
		AckPolicy:     jetstream.AckExplicitPolicy,
		MaxDeliver:    s.maxDeliver,
		AckWait:       s.ackWait,
		DeliverPolicy: jetstream.DeliverAllPolicy,
	})
}

func (s *Service) ensureAppLocked(ctx context.Context, app string, subscribes []string) error {
	sorted := append([]string(nil), subscribes...)
	sort.Strings(sorted)
	rev := permRevision(s.url, app, sorted)
	credsPath := filepath.Join(s.credsDir, app+".creds")

	prev := s.apps[app]
	needMint := prev == nil || prev.rev != rev
	if !needMint {
		if _, err := os.Stat(credsPath); err != nil {
			needMint = true
		}
	}

	if needMint {
		pub, creds, err := s.auth.mintAppCreds(app, sorted)
		if err != nil {
			return err
		}
		if err := writeFileAtomic(credsPath, creds, 0o600); err != nil {
			return fmt.Errorf("write creds for %s: %w", app, err)
		}
		if prev != nil && prev.pubKey != "" {
			if err := s.revokePubKeyLocked(prev.pubKey); err != nil {
				s.logf("bus: revoke old key for %s: %v", app, err)
			}
		}
		s.apps[app] = &appState{
			pubKey:     pub,
			credsPath:  credsPath,
			subscribes: sorted,
			rev:        rev,
		}
	}

	// Ensure durable pull consumers exist for every declared subscription.
	desiredConsumers := make(map[string]bool, len(sorted))
	for _, sub := range sorted {
		cname := ConsumerName(app, sub)
		desiredConsumers[cname] = true
		_, err := s.js.CreateOrUpdateConsumer(ctx, StreamEvents, jetstream.ConsumerConfig{
			Name:          cname,
			Durable:       cname,
			Description:   consumerDescription(app, sub),
			FilterSubject: sub,
			AckPolicy:     jetstream.AckExplicitPolicy,
			MaxDeliver:    s.maxDeliver,
			AckWait:       s.ackWait,
			DeliverPolicy: jetstream.DeliverAllPolicy,
		})
		if err != nil {
			return fmt.Errorf("ensure consumer %s for %s: %w", cname, app, err)
		}
	}

	// Remove durable consumers that previously belonged to this app's removed
	// subscriptions so stale consumers don't keep accumulating lag.
	if prev != nil {
		for _, oldSub := range prev.subscribes {
			if slices.Contains(sorted, oldSub) {
				continue
			}
			oldName := ConsumerName(app, oldSub)
			if err := s.js.DeleteConsumer(ctx, StreamEvents, oldName); err != nil && !errors.Is(err, jetstream.ErrConsumerNotFound) {
				s.logf("bus: delete old consumer %s: %v", oldName, err)
			}
		}
	}

	// Also clean up any consumer on the stream whose Description names this app
	// but is no longer declared (for example after a daemon restart).
	stream, err := s.js.Stream(ctx, StreamEvents)
	if err == nil {
		for ci := range stream.ListConsumers(ctx).Info() {
			owner, _ := parseConsumerDescription(ci.Config.Description)
			if owner == app && !desiredConsumers[ci.Name] {
				if err := s.js.DeleteConsumer(ctx, StreamEvents, ci.Name); err != nil && !errors.Is(err, jetstream.ErrConsumerNotFound) {
					s.logf("bus: prune consumer %s: %v", ci.Name, err)
				}
			}
		}
	}
	return nil
}

func (s *Service) revokePubKeyLocked(pubKey string) error {
	if pubKey == "" {
		return nil
	}
	newJWT, err := s.auth.revokeUser(pubKey)
	if err != nil {
		return err
	}
	if err := s.resolver.Store(s.auth.acctPub, newJWT); err != nil {
		return err
	}
	if acct, err := s.ns.LookupAccount(s.auth.acctPub); err == nil {
		s.ns.UpdateAccountClaims(acct, s.auth.acctClaims)
	}
	return nil
}

// CredsPath returns the on-disk .creds path for app if provisioned.
func (s *Service) CredsPath(app string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.apps[app]
	if !ok {
		return "", false
	}
	return st.credsPath, true
}

// AppOwner extracts the app name from a concrete subject "outpost.<app>.<obj>.<act>".
func AppOwner(subject string) string {
	parts := strings.Split(subject, ".")
	if len(parts) < 2 || parts[0] != "outpost" {
		return ""
	}
	return parts[1]
}
