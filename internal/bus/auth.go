package bus

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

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
	acctClaims *jwt.AccountClaims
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
		acctClaims: acctClaims,
		acctJWT:    acctJWT,
		adminKP:    adminKP,
		adminJWT:   adminJWT,
		adminSeed:  raw.AdminSeed,
		adminCreds: string(adminCredsBytes),
	}, nil
}

// mintAppCreds mints a fresh NKey user and signed User JWT granting app
// permission to publish under outpost.<app>.> and consume strictly from its
// declared subscriptions and durable consumers.
func (a *authMaterial) mintAppCreds(app string, subscribes []string) (pubKey string, creds []byte, err error) {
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

	// Publish permissions: only under outpost.<app>.>, plus JetStream API
	// endpoints needed to look up stream info and pull/ack its own consumers.
	claims.Pub.Allow.Add("outpost." + app + ".>")
	claims.Pub.Allow.Add("$JS.API.INFO")
	claims.Pub.Allow.Add("$JS.API.STREAM.INFO." + StreamEvents)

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

	// Never allow apps to publish to the DLQ or create dynamic consumers.
	claims.Pub.Deny.Add("outpost.dlq.>")
	claims.Pub.Deny.Add("$JS.API.CONSUMER.CREATE.>")
	claims.Pub.Deny.Add("$JS.API.STREAM.CREATE.>")

	userJWT, err := claims.Encode(a.acctKP)
	if err != nil {
		return "", nil, fmt.Errorf("encode user jwt for %s: %w", app, err)
	}
	formatted, err := jwt.FormatUserConfig(userJWT, seed)
	if err != nil {
		return "", nil, fmt.Errorf("format creds for %s: %w", app, err)
	}
	return pub, formatted, nil
}

// revokeUser adds pubKey to the account's revocation list and re-signs the
// account JWT.
func (a *authMaterial) revokeUser(pubKey string) (string, error) {
	if pubKey == "" {
		return a.acctJWT, nil
	}
	a.acctClaims.RevokeAt(pubKey, time.Now().UTC())
	encoded, err := a.acctClaims.Encode(a.opKP)
	if err != nil {
		return "", err
	}
	a.acctJWT = encoded
	return encoded, nil
}

// permRevision computes a stable hash of an app's bus URL and sorted subscriptions.
func permRevision(url, app string, subscribes []string) string {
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
