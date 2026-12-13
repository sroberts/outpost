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

// Default size caps, which [bus] in config.toml can change. Retention alone
// bounds the streams by age, not size, and the account's JetStream quota is
// unlimited, so without these one app publishing in a loop could fill the
// disk Outpost and every app share. Past a cap the oldest events go first,
// as they would by age.
const (
	maxEventsBytes = 1 << 30   // OUTPOST
	maxDLQBytes    = 256 << 20 // OUTPOST_DLQ
	maxEventSize   = 1 << 20   // one event, the broker's own default payload cap
)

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
	// MaxEventsBytes caps the OUTPOST stream (default 1 GiB).
	MaxEventsBytes int64
	// MaxDLQBytes caps the OUTPOST_DLQ stream (default 256 MiB).
	MaxDLQBytes int64
	// MaxEventSize is the largest one event may be (default 1 MiB).
	MaxEventSize int32
	// Declared, when set, says whether app still has a manifest. On start the
	// bus re-mints creds only for apps it says yes to, so one removed while
	// the daemon was down isn't given new ones until the first apply.
	Declared func(app string) bool
	// Logf receives operational log lines.
	Logf func(format string, v ...any)
}

type appState struct {
	pubKey     string
	credsPath  string
	publishes  []string // relative to outpost.<app>., as declared
	subscribes []string
	rev        string
	// ready is whether every declared subscription's consumer was made. The
	// creds come first, so a consumer that failed is tried again when the
	// app next starts rather than only at the next apply.
	ready bool
}

// Service owns the embedded NATS server, JetStream streams, per-app credentials,
// durable consumers, and dead-letter router. It is safe for concurrent use.
type Service struct {
	dataDir    string
	credsDir   string
	retention  time.Duration
	maxDeliver int
	maxEvents  int64
	maxDLQ     int64
	maxEvent   int32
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
	accounts map[string]*appAccount
	dlqSubs  []*nats.Subscription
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
	maxEvents := opts.MaxEventsBytes
	if maxEvents <= 0 {
		maxEvents = maxEventsBytes
	}
	maxDLQ := opts.MaxDLQBytes
	if maxDLQ <= 0 {
		maxDLQ = maxDLQBytes
	}
	maxEvent := opts.MaxEventSize
	if maxEvent <= 0 {
		maxEvent = maxEventSize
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
	if maxEvent > maxEventSize {
		// The broker refuses any message past its own payload cap before
		// the stream's is looked at, so a larger event needs both raised.
		sopts.MaxPayload = maxEvent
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
		maxEvents:  maxEvents,
		maxDLQ:     maxDLQ,
		maxEvent:   maxEvent,
		ackWait:    ackWait,
		logf:       logf,
		auth:       auth,
		resolver:   resolver,
		ns:         ns,
		url:        clientURL,
		nc:         nc,
		js:         js,
		apps:       make(map[string]*appState),
		accounts:   make(map[string]*appAccount),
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
	s.remintFromDisk(ctx, opts.Declared)
	return s, nil
}

// remintFromDisk gives every app that had creds before this start new ones
// with the same subscriptions, straight away. App accounts don't outlive the
// daemon, so the old files no longer authenticate, and an app still running
// from before would otherwise be refused each time it reconnected until the
// first apply got round to it; nats.go gives up after the same refusal twice.
// SyncApps then holds each to its manifest as usual.
func (s *Service) remintFromDisk(ctx context.Context, declared func(string) bool) {
	entries, err := os.ReadDir(s.credsDir)
	if err != nil {
		s.logf("bus: read creds dir: %v", err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range entries {
		app, ok := strings.CutSuffix(e.Name(), ".creds")
		if !ok || e.IsDir() || ValidateAppName(app) != nil {
			continue
		}
		if declared != nil && !declared(app) {
			// Removed while the daemon was down: its old creds no longer
			// authenticate, and it gets no new ones.
			_ = os.Remove(filepath.Join(s.credsDir, e.Name())) // best effort; invalid already
			continue
		}
		pubs, subs, err := credsGrant(filepath.Join(s.credsDir, e.Name()), app)
		if err != nil {
			s.logf("bus: read old creds for %s: %v", app, err)
			continue
		}
		if err := s.ensureAppLocked(ctx, app, pubs, subs); err != nil {
			s.logf("bus: remint creds for %s: %v", app, err)
		}
	}
}

// credsGrant is what a .creds file for app was minted to publish, relative
// to outpost.<app>., and the subscriptions it was minted for. Creds from
// before publishes were enforced allow outpost.<app>.>, which names no
// subject, so they come back with none: the next apply restores the rest.
func credsGrant(path, app string) (publishes, subscribes []string, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	token, err := jwt.ParseDecoratedJWT(data)
	if err != nil {
		return nil, nil, err
	}
	claims, err := jwt.DecodeUserClaims(token)
	if err != nil {
		return nil, nil, err
	}
	for _, sub := range claims.Sub.Allow {
		if sub != "_INBOX.>" && ValidatePattern(sub) == nil {
			subscribes = append(subscribes, sub)
		}
	}
	prefix := "outpost." + app + "."
	for _, pub := range claims.Pub.Allow {
		rel, ok := strings.CutPrefix(pub, prefix)
		if ok && rel != NotificationEvent && !strings.ContainsAny(rel, "*>") {
			publishes = append(publishes, rel)
		}
	}
	return publishes, subscribes, nil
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
		MaxBytes:   s.maxEvents,
		MaxMsgSize: s.maxEvent,
		Discard:    jetstream.DiscardOld,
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
		MaxBytes:    s.maxDLQ,
		Discard:     jetstream.DiscardOld,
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
	dlqSubs := s.dlqSubs
	dlqStop := s.dlqStop
	s.mu.Unlock()

	if dlqStop != nil {
		dlqStop()
	}
	for _, sub := range dlqSubs {
		_ = sub.Unsubscribe() // shutting down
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

	// One app that can't be provisioned mustn't stop the rest, and above all
	// mustn't stop removed apps below from losing their credentials.
	var errs []error
	active := make(map[string]bool, len(decls))
	for _, d := range decls {
		if d.Name == "" {
			continue
		}
		// A service whose name can't be a subject token gets no place on
		// the bus, as its manifest's validation says; that's only an error
		// when it asked for one, which validation refuses before here.
		if ValidateAppName(d.Name) != nil && len(d.Publishes) == 0 && len(d.Subscribes) == 0 {
			continue
		}
		active[d.Name] = true
		if err := s.ensureAppLocked(ctx, d.Name, d.Publishes, d.Subscribes); err != nil {
			errs = append(errs, err)
		}
	}

	// Revoke credentials for apps that are no longer declared.
	for name, st := range s.apps {
		if active[name] {
			continue
		}
		if err := s.revokeAppLocked(name, st.pubKey); err != nil {
			s.logf("bus: revoke removed app %s: %v", name, err)
		}
		_ = os.Remove(st.credsPath) // best effort cleanup
		delete(s.apps, name)
	}

	// Delete durable consumers owned by apps that are no longer declared,
	// including ones left from before a daemon restart, so they don't sit
	// on the stream accumulating lag forever. Internal consumers (push) are
	// not apps and are left alone.
	if stream, err := s.js.Stream(ctx, StreamEvents); err == nil {
		for ci := range stream.ListConsumers(ctx).Info() {
			owner, _ := parseConsumerDescription(ci.Config.Description)
			if owner == "" || active[owner] || isInternalConsumer(ci.Config.Description) {
				continue
			}
			if err := s.js.DeleteConsumer(ctx, StreamEvents, ci.Name); err != nil && !errors.Is(err, jetstream.ErrConsumerNotFound) {
				s.logf("bus: delete consumer %s of removed app %s: %v", ci.Name, owner, err)
			}
		}
	} else {
		errs = append(errs, fmt.Errorf("prune consumers: %w", err))
	}
	return errors.Join(errs...)
}

// EnsureApp ensures credentials and durable consumers exist for a single app.
func (s *Service) EnsureApp(ctx context.Context, app string, subscribes []string) (credsPath string, rev string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", "", errors.New("bus: service is closed")
	}
	// What it may publish stays as its last declaration said.
	var pubs []string
	if st := s.apps[app]; st != nil {
		pubs = st.publishes
	}
	if err := s.ensureAppLocked(ctx, app, pubs, subscribes); err != nil {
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
	if ValidateAppName(service) != nil {
		// Not one for the bus (see SyncApps), and asked on every start.
		return nil, ""
	}
	st, ok := s.apps[service]
	if !ok || !st.ready {
		var pubs, subs []string
		if ok {
			pubs, subs = st.publishes, st.subscribes
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.ensureAppLocked(ctx, service, pubs, subs); err != nil {
			s.logf("bus: provision creds for %s: %v", service, err)
		}
		// Creds it still holds work even if a consumer didn't come up.
		if st = s.apps[service]; st == nil {
			return nil, ""
		}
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
	if current, ok, err := s.consumerOwner(ctx, consumerName); err != nil {
		return nil, err
	} else if ok && current != owner {
		return nil, fmt.Errorf("bus: consumer %s already belongs to %q", consumerName, current)
	}
	return s.js.CreateOrUpdateConsumer(ctx, StreamEvents, jetstream.ConsumerConfig{
		Name:          consumerName,
		Durable:       consumerName,
		Description:   internalConsumerDescription(owner, filterSubject),
		FilterSubject: filterSubject,
		AckPolicy:     jetstream.AckExplicitPolicy,
		MaxDeliver:    s.maxDeliver,
		AckWait:       s.ackWait,
		DeliverPolicy: jetstream.DeliverAllPolicy,
	})
}

func (s *Service) ensureAppLocked(ctx context.Context, app string, publishes, subscribes []string) error {
	if err := ValidateAppName(app); err != nil {
		return err
	}
	sorted := append([]string(nil), subscribes...)
	sort.Strings(sorted)
	pubs := append([]string(nil), publishes...)
	sort.Strings(pubs)
	if err := s.checkConsumersFreeLocked(ctx, app, sorted); err != nil {
		// A clash means what it held before is no longer what its manifest
		// says. A lookup that failed says nothing about the app, so it keeps
		// what it has and the next apply tries again.
		var clash errConsumerClash
		if prev := s.apps[app]; prev != nil && errors.As(err, &clash) {
			if rerr := s.revokeAppLocked(app, prev.pubKey); rerr != nil {
				s.logf("bus: revoke %s: %v", app, rerr)
			}
			_ = os.Remove(prev.credsPath) // best effort: revoked already
			delete(s.apps, app)
		}
		return err
	}
	rev := permRevision(s.url, app, pubs, sorted)
	credsPath := filepath.Join(s.credsDir, app+".creds")

	prev := s.apps[app]
	needMint := prev == nil || prev.rev != rev
	if !needMint {
		if _, err := os.Stat(credsPath); err != nil {
			needMint = true
		}
	}

	if needMint {
		acct := s.accounts[app]
		if acct == nil {
			var err error
			if acct, err = newAppAccount(app); err != nil {
				return fmt.Errorf("create account for %s: %w", app, err)
			}
			s.accounts[app] = acct
		}
		acct.claims.Imports = appImports(s.auth.acctPub, app, pubs, sorted)
		if prev != nil && prev.pubKey != "" {
			acct.claims.RevokeAt(prev.pubKey, time.Now().UTC())
		}
		if err := s.publishAccountLocked(acct); err != nil {
			return fmt.Errorf("update account for %s: %w", app, err)
		}
		pub, creds, err := mintAppCreds(acct, app, pubs, sorted)
		if err != nil {
			return err
		}
		if err := writeFileAtomic(credsPath, creds, 0o600); err != nil {
			return fmt.Errorf("write creds for %s: %w", app, err)
		}
		s.apps[app] = &appState{
			pubKey:     pub,
			credsPath:  credsPath,
			publishes:  pubs,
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
			s.apps[app].ready = false
			return fmt.Errorf("ensure consumer %s for %s: %w", cname, app, err)
		}
	}
	s.apps[app].ready = true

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
			if owner == app && !desiredConsumers[ci.Name] && !isInternalConsumer(ci.Config.Description) {
				if err := s.js.DeleteConsumer(ctx, StreamEvents, ci.Name); err != nil && !errors.Is(err, jetstream.ErrConsumerNotFound) {
					s.logf("bus: prune consumer %s: %v", ci.Name, err)
				}
			}
		}
	}
	return nil
}

// ValidateAppName reports whether app can be given a place on the bus. Its
// name becomes a subject token in outpost.<app>.> and a file name under
// creds/, so a dot, a wildcard or a path separator in it would reach into
// another app's subjects or out of that directory; and outpost.dlq.* is the
// dead-letter queue's.
func ValidateAppName(app string) error {
	if app == "" {
		return errors.New("bus: app name is required")
	}
	if app == "dlq" {
		return fmt.Errorf("bus: app name %q is reserved for the dead-letter queue", app)
	}
	for _, r := range app {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_'
		if !ok {
			return fmt.Errorf("bus: app name %q can't be a subject token: use only letters, digits, '-' or '_'", app)
		}
	}
	return nil
}

// checkConsumersFreeLocked refuses a subscription whose consumer name is
// already another owner's. ConsumerName joins tokens with '-', which names
// may contain too, so app "a" subscribing to outpost.b.c.d and app "a-b"
// subscribing to outpost.c.d come to the same name; without this the second
// would take over the first's consumer, and be given creds to pull from it.
func (s *Service) checkConsumersFreeLocked(ctx context.Context, app string, subs []string) error {
	// One app's own subjects can collide the same way (outpost.x.c-d.e and
	// outpost.x-c.d.e, or outpost.x.* and outpost.x.any): both would share
	// one consumer, its filter left as whichever was written last, so one
	// subscription would silently get the other's events.
	mine := make(map[string]string, len(subs))
	for _, sub := range subs {
		cname := ConsumerName(app, sub)
		if other, dup := mine[cname]; dup {
			return errConsumerClash{fmt.Errorf("bus: %s can't subscribe to both %s and %s: they share the consumer name %s", app, other, sub, cname)}
		}
		mine[cname] = sub
	}
	for _, sub := range subs {
		cname := ConsumerName(app, sub)
		owner, ok, err := s.consumerOwner(ctx, cname)
		if err != nil {
			return fmt.Errorf("bus: check consumer %s for %s: %w", cname, app, err)
		}
		if ok && owner != app {
			return errConsumerClash{fmt.Errorf("bus: %s can't subscribe to %s: its consumer name %s already belongs to %q", app, sub, cname, owner)}
		}
	}
	return nil
}

// errConsumerClash is a subscription refused because its consumer name is
// taken, as opposed to one that couldn't be checked.
type errConsumerClash struct{ error }

func (e errConsumerClash) Unwrap() error { return e.error }

// consumerOwner is who a consumer on OUTPOST was made for, if it exists.
func (s *Service) consumerOwner(ctx context.Context, cname string) (string, bool, error) {
	c, err := s.js.Consumer(ctx, StreamEvents, cname)
	if errors.Is(err, jetstream.ErrConsumerNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	owner, _ := parseConsumerDescription(c.CachedInfo().Config.Description)
	return owner, true, nil
}

// revokeAppLocked revokes app's current user and takes away every import
// its account had, so nothing it was given still works.
func (s *Service) revokeAppLocked(app, pubKey string) error {
	acct := s.accounts[app]
	if acct == nil {
		return nil
	}
	acct.claims.Imports = nil
	if pubKey != "" {
		acct.claims.RevokeAt(pubKey, time.Now().UTC())
	}
	return s.publishAccountLocked(acct)
}

// publishAccountLocked signs acct's claims and hands them to the server, which
// applies changed imports and revocations to connections already open.
func (s *Service) publishAccountLocked(acct *appAccount) error {
	encoded, err := acct.claims.Encode(s.auth.opKP)
	if err != nil {
		return err
	}
	if err := s.resolver.Store(acct.pub, encoded); err != nil {
		return err
	}
	// LookupAccount registers an account it hasn't seen from the resolver,
	// already current; one it has needs the new claims applied.
	if a, err := s.ns.LookupAccount(acct.pub); err == nil {
		claims, err := jwt.DecodeAccountClaims(encoded)
		if err != nil {
			return err
		}
		s.ns.UpdateAccountClaims(a, claims)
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
