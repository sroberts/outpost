package bus

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nkeys"
)

// busKeys holds the persisted NKey seeds for the embedded NATS operator,
// accounts, and internal admin user so credentials stay valid across restarts.
type busKeys struct {
	OperatorSeed string `json:"operator_seed"`
	SystemSeed   string `json:"system_seed"`
	AccountSeed  string `json:"account_seed"`
	AdminSeed    string `json:"admin_seed"`
}

type authMaterial struct {
	opKP       nkeys.KeyPair
	opPub      string
	opClaims   *jwt.OperatorClaims
	opJWT      string
	sysKP      nkeys.KeyPair
	sysPub     string
	sysJWT     string
	acctKP     nkeys.KeyPair
	acctPub    string
	acctJWT    string
	adminKP    nkeys.KeyPair
	adminJWT   string
	adminSeed  string
	adminCreds string
}

func loadOrCreateKeys(dir string) (*authMaterial, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create bus dir: %w", err)
	}
	keysPath := filepath.Join(dir, "keys.json")
	var raw busKeys
	data, err := os.ReadFile(keysPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("read bus keys: %w", err)
		}
		if raw, err = generateKeys(); err != nil {
			return nil, err
		}
		encoded, err := json.MarshalIndent(raw, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := writeFileAtomic(keysPath, encoded, 0o600); err != nil {
			return nil, fmt.Errorf("save bus keys: %w", err)
		}
	} else if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse bus keys: %w", err)
	}

	return buildAuthMaterial(raw)
}

func generateKeys() (busKeys, error) {
	op, err := nkeys.CreateOperator()
	if err != nil {
		return busKeys{}, err
	}
	sys, err := nkeys.CreateAccount()
	if err != nil {
		return busKeys{}, err
	}
	acct, err := nkeys.CreateAccount()
	if err != nil {
		return busKeys{}, err
	}
	adm, err := nkeys.CreateUser()
	if err != nil {
		return busKeys{}, err
	}
	opSeed, err := op.Seed()
	if err != nil {
		return busKeys{}, err
	}
	sysSeed, err := sys.Seed()
	if err != nil {
		return busKeys{}, err
	}
	acctSeed, err := acct.Seed()
	if err != nil {
		return busKeys{}, err
	}
	admSeed, err := adm.Seed()
	if err != nil {
		return busKeys{}, err
	}
	return busKeys{
		OperatorSeed: string(opSeed),
		SystemSeed:   string(sysSeed),
		AccountSeed:  string(acctSeed),
		AdminSeed:    string(admSeed),
	}, nil
}

func buildAuthMaterial(raw busKeys) (*authMaterial, error) {
	opKP, err := nkeys.FromSeed([]byte(raw.OperatorSeed))
	if err != nil {
		return nil, fmt.Errorf("operator seed: %w", err)
	}
	opPub, err := opKP.PublicKey()
	if err != nil {
		return nil, err
	}
	sysKP, err := nkeys.FromSeed([]byte(raw.SystemSeed))
	if err != nil {
		return nil, fmt.Errorf("system account seed: %w", err)
	}
	sysPub, err := sysKP.PublicKey()
	if err != nil {
		return nil, err
	}
	acctKP, err := nkeys.FromSeed([]byte(raw.AccountSeed))
	if err != nil {
		return nil, fmt.Errorf("outpost account seed: %w", err)
	}
	acctPub, err := acctKP.PublicKey()
	if err != nil {
		return nil, err
	}
	adminKP, err := nkeys.FromSeed([]byte(raw.AdminSeed))
	if err != nil {
		return nil, fmt.Errorf("admin user seed: %w", err)
	}
	adminPub, err := adminKP.PublicKey()
	if err != nil {
		return nil, err
	}

	opClaims := jwt.NewOperatorClaims(opPub)
	opClaims.Name = "OUTPOST"
	opClaims.SystemAccount = sysPub
	opJWT, err := opClaims.Encode(opKP)
	if err != nil {
		return nil, fmt.Errorf("encode operator jwt: %w", err)
	}

	sysClaims := jwt.NewAccountClaims(sysPub)
	sysClaims.Name = "SYS"
	sysJWT, err := sysClaims.Encode(opKP)
	if err != nil {
		return nil, fmt.Errorf("encode system account jwt: %w", err)
	}

	acctClaims := jwt.NewAccountClaims(acctPub)
	acctClaims.Name = "OUTPOST"
	// Enable JetStream on the Outpost account with unlimited local quotas.
	acctClaims.Limits.JetStreamLimits = jwt.JetStreamLimits{
		MemoryStorage: jwt.NoLimit,
		DiskStorage:   jwt.NoLimit,
		Streams:       jwt.NoLimit,
		Consumer:      jwt.NoLimit,
		MaxAckPending: jwt.NoLimit,
	}
	acctClaims.Exports = outpostExports()
	acctJWT, err := acctClaims.Encode(opKP)
	if err != nil {
		return nil, fmt.Errorf("encode outpost account jwt: %w", err)
	}

	adminClaims := jwt.NewUserClaims(adminPub)
	adminClaims.Name = "outpost-admin"
	adminClaims.Pub.Allow.Add(">")
	adminClaims.Sub.Allow.Add(">")
	adminJWT, err := adminClaims.Encode(acctKP)
	if err != nil {
		return nil, fmt.Errorf("encode admin jwt: %w", err)
	}
	adminCredsBytes, err := jwt.FormatUserConfig(adminJWT, []byte(raw.AdminSeed))
	if err != nil {
		return nil, fmt.Errorf("format admin creds: %w", err)
	}

	return &authMaterial{
		opKP:       opKP,
		opPub:      opPub,
		opClaims:   opClaims,
		opJWT:      opJWT,
		sysKP:      sysKP,
		sysPub:     sysPub,
		sysJWT:     sysJWT,
		acctKP:     acctKP,
		acctPub:    acctPub,
		acctJWT:    acctJWT,
		adminKP:    adminKP,
		adminJWT:   adminJWT,
		adminSeed:  raw.AdminSeed,
		adminCreds: string(adminCredsBytes),
	}, nil
}

// outpostExports is what the Outpost account, which holds JetStream and the
// streams, offers the per-app accounts. Each app lives in an account of its
// own and reaches the bus only through imports Outpost signs for it, because
// within one account nothing stops a client from naming any subject as a
// request's reply: JetStream's own answers (a PubAck, or a pulled event the
// app wrote itself) then land on that subject, and the stream stores them as
// another app's event. Across accounts a reply goes back into the requester's
// account, where only its own imports lead anywhere. Separate accounts also
// keep each app's _INBOX replies out of every other app's sight.
func outpostExports() jwt.Exports {
	return jwt.Exports{
		// An app's publishes under outpost.<app>.> arrive as service requests,
		// so JetStream's PubAck comes back as the response.
		{Name: "events", Subject: "outpost.>", Type: jwt.Service, ResponseType: jwt.ResponseTypeSingleton},
		// Live delivery of declared subjects to core subscriptions.
		{Name: "live", Subject: "outpost.>", Type: jwt.Stream},
		// Importing $JS.API.INFO is what stops the server answering an app's
		// JetStream requests itself with "not enabled for account".
		{Name: "js-info", Subject: "$JS.API.INFO", Type: jwt.Service, ResponseType: jwt.ResponseTypeSingleton},
		// No $JS.API.STREAM.INFO: its subjects_filter lists every subject in
		// the stream with a count, which would show each app what all the
		// others publish. An app binds to its consumers by name instead.
		{Name: "consumer-info", Subject: "$JS.API.CONSUMER.INFO." + StreamEvents + ".*", Type: jwt.Service, ResponseType: jwt.ResponseTypeSingleton},
		{Name: "consumer-next", Subject: "$JS.API.CONSUMER.MSG.NEXT." + StreamEvents + ".*", Type: jwt.Service, ResponseType: jwt.ResponseTypeStream},
		{Name: "consumer-ack", Subject: "$JS.ACK." + StreamEvents + ".*.>", Type: jwt.Service, ResponseType: jwt.ResponseTypeSingleton},
	}
}

// appAccount is an app's own NATS account. Its keys live only in memory, so
// a daemon restart leaves every earlier .creds file signed by an account the
// server no longer knows: nothing minted before survives a restart, whatever
// revocations were lost with it.
type appAccount struct {
	kp     nkeys.KeyPair
	pub    string
	claims *jwt.AccountClaims
}

func newAppAccount(app string) (*appAccount, error) {
	kp, err := nkeys.CreateAccount()
	if err != nil {
		return nil, err
	}
	pub, err := kp.PublicKey()
	if err != nil {
		return nil, err
	}
	claims := jwt.NewAccountClaims(pub)
	claims.Name = "app-" + app
	return &appAccount{kp: kp, pub: pub, claims: claims}, nil
}

// NotificationEvent is what an app publishes, under its own prefix, to send
// a push notification (spec §bus, notifications). Every app may, declared
// or not: the notification service is Outpost's, not another app's.
const NotificationEvent = "notification.created"

// PublishSubjects is the full subjects app may publish: each of its
// declared publishes, relative to outpost.<app>., and NotificationEvent.
// Nothing else, so a subscriber can read from an app's manifest everything
// it can emit, and a compromised app can't send an event it never
// declared (#215).
func PublishSubjects(app string, publishes []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range append(append([]string(nil), publishes...), NotificationEvent) {
		subj := "outpost." + app + "." + p
		if !seen[subj] {
			seen[subj] = true
			out = append(out, subj)
		}
	}
	sort.Strings(out)
	return out
}

// appImports is everything app's account may reach in the Outpost account:
// publishing its declared subjects, the subjects it subscribes to live, and
// its own durable consumers. Nothing else in the Outpost account is visible
// to it.
func appImports(outpostPub, app string, publishes, subscribes []string) jwt.Imports {
	imps := jwt.Imports{
		{Name: "js-info", Subject: "$JS.API.INFO", Account: outpostPub, Type: jwt.Service},
	}
	for _, subj := range PublishSubjects(app, publishes) {
		imps = append(imps, &jwt.Import{Name: "publish " + subj, Subject: jwt.Subject(subj), Account: outpostPub, Type: jwt.Service})
	}
	for _, sub := range subscribes {
		cname := ConsumerName(app, sub)
		imps = append(imps,
			&jwt.Import{Name: "live " + sub, Subject: jwt.Subject(sub), Account: outpostPub, Type: jwt.Stream},
			&jwt.Import{Name: "info " + cname, Subject: jwt.Subject("$JS.API.CONSUMER.INFO." + StreamEvents + "." + cname), Account: outpostPub, Type: jwt.Service},
			&jwt.Import{Name: "next " + cname, Subject: jwt.Subject("$JS.API.CONSUMER.MSG.NEXT." + StreamEvents + "." + cname), Account: outpostPub, Type: jwt.Service},
			&jwt.Import{Name: "ack " + cname, Subject: jwt.Subject("$JS.ACK." + StreamEvents + "." + cname + ".>"), Account: outpostPub, Type: jwt.Service},
		)
	}
	return imps
}

// mintAppCreds mints a fresh NKey user, signed by app's own account, granting
// permission to publish its declared subjects (PublishSubjects) and consume
// strictly from its declared subscriptions and durable consumers. The
// account's imports are the real boundary; these permissions say the same
// again at the user.
func mintAppCreds(acct *appAccount, app string, publishes, subscribes []string) (pubKey string, creds []byte, err error) {
	kp, err := nkeys.CreateUser()
	if err != nil {
		return "", nil, err
	}
	pub, err := kp.PublicKey()
	if err != nil {
		return "", nil, err
	}
	seed, err := kp.Seed()
	if err != nil {
		return "", nil, err
	}

	claims := jwt.NewUserClaims(pub)
	claims.Name = "app-" + app

	// Publish permissions: only its declared subjects, plus the JetStream
	// API endpoints needed to pull and ack its own consumers.
	for _, subj := range PublishSubjects(app, publishes) {
		claims.Pub.Allow.Add(subj)
	}
	claims.Pub.Allow.Add("$JS.API.INFO")

	// Subscribe permissions: _INBOX.> for request-reply & pull deliveries, plus
	// exact declared subjects (no undeclared subscriptions).
	claims.Sub.Allow.Add("_INBOX.>")
	for _, sub := range subscribes {
		cname := ConsumerName(app, sub)
		claims.Pub.Allow.Add("$JS.API.CONSUMER.INFO." + StreamEvents + "." + cname)
		claims.Pub.Allow.Add("$JS.API.CONSUMER.MSG.NEXT." + StreamEvents + "." + cname)
		claims.Pub.Allow.Add("$JS.ACK." + StreamEvents + "." + cname + ".>")
		claims.Sub.Allow.Add(sub)
	}

	// Never allow apps to publish to or read the DLQ, or create consumers
	// or streams. A declared wildcard such as outpost.*.> would otherwise
	// take in outpost.dlq.<other app>.
	claims.Pub.Deny.Add("outpost.dlq.>")
	claims.Sub.Deny.Add("outpost.dlq.>")
	claims.Pub.Deny.Add("$JS.API.CONSUMER.CREATE.>")
	claims.Pub.Deny.Add("$JS.API.STREAM.CREATE.>")

	userJWT, err := claims.Encode(acct.kp)
	if err != nil {
		return "", nil, fmt.Errorf("encode user jwt for %s: %w", app, err)
	}
	formatted, err := jwt.FormatUserConfig(userJWT, seed)
	if err != nil {
		return "", nil, fmt.Errorf("format creds for %s: %w", app, err)
	}
	return pub, formatted, nil
}

// permRevision computes a stable hash of an app's bus URL and what it may
// publish and subscribe to, so changing either mints new credentials.
func permRevision(url, app string, publishes, subscribes []string) string {
	sorted := append([]string(nil), subscribes...)
	sort.Strings(sorted)
	h := sha256.New()
	h.Write([]byte(url))
	h.Write([]byte{0})
	h.Write([]byte(app))
	for _, s := range sorted {
		h.Write([]byte{0})
		h.Write([]byte(s))
	}
	// Publishes after a separator no subject can hold, so moving a subject
	// from one list to the other changes the hash.
	h.Write([]byte{0, 1})
	for _, s := range PublishSubjects(app, publishes) {
		h.Write([]byte{0})
		h.Write([]byte(s))
	}
	return "bus:" + hex.EncodeToString(h.Sum(nil)[:8])
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// consumerDescription encodes app ownership and filter subject into the
// JetStream consumer's Description field so DLQ routing survives restarts.
func consumerDescription(app, filterSubject string) string {
	return "app=" + app + " subject=" + filterSubject
}

// internalConsumerDescription is consumerDescription for a consumer an Outpost
// component owns rather than an app. The marker keeps app reconciliation from
// pruning it, even if an app shares the component's name.
func internalConsumerDescription(owner, filterSubject string) string {
	return consumerDescription(owner, filterSubject) + " internal=1"
}

func isInternalConsumer(desc string) bool {
	return slices.Contains(strings.Fields(desc), "internal=1")
}

func parseConsumerDescription(desc string) (app, filterSubject string) {
	for _, part := range strings.Fields(desc) {
		if v, ok := strings.CutPrefix(part, "app="); ok {
			app = v
		} else if v, ok := strings.CutPrefix(part, "subject="); ok {
			filterSubject = v
		}
	}
	return app, filterSubject
}
