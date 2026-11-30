package auth

import (
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
	"unicode/utf8"
)

// SecurityKey is one WebAuthn credential a user signs in with after their
// password. The store keeps what checking an assertion needs and nothing about
// the ceremony itself, which is the gateway's business.
type SecurityKey struct {
	ID           int64 // the row, for removing it; never reused
	Name         string
	CredentialID []byte
	PublicKey    []byte // COSE, as the authenticator gave it
	SignCount    uint32
	AAGUID       []byte
	Transports   []string
	// BackupEligible and BackupState are the authenticator's BE and BS
	// flags. BE never changes for a credential, and a check compares it.
	BackupEligible bool
	BackupState    bool
	CreatedAt      time.Time
	LastUsedAt     time.Time // zero means never
}

var (
	// ErrKeyExists is a credential already enrolled, by this user or anyone.
	ErrKeyExists = errors.New("that security key is already added")
	// ErrNoSuchKey is a key that isn't the user's, or is already gone.
	ErrNoSuchKey = errors.New("no such security key")
	// ErrLastKey is the removal of a user's only key while one is required
	// of them.
	ErrLastKey = errors.New("that is the only security key, and one is required")
	// ErrBadRecoveryCode covers a code that was never issued, was used
	// already, or was replaced.
	ErrBadRecoveryCode = errors.New("that recovery code isn't right, or was already used")
)

// MaxKeyName bounds a key's name, which the account page shows in a row.
const MaxKeyName = 64

// maxKeysPerUser bounds what one account can make the store keep. A user with
// this many has every key they could carry and then some.
const maxKeysPerUser = 25

// ValidKeyName checks a security key's name: one line of printable text.
func ValidKeyName(name string) error {
	if utf8.RuneCountInString(name) > MaxKeyName {
		return fmt.Errorf("a key's name can be at most %d characters", MaxKeyName)
	}
	return validText("key name", name)
}

// UserHandle is the WebAuthn user handle for a user: their row id, which
// stays the same however their name is shown, and says nothing about them.
func (s *Store) UserHandle(username string) ([]byte, error) {
	id, err := mustUserID(s.db, username)
	if err != nil {
		return nil, err
	}
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, uint64(id))
	return b, nil
}

// AddSecurityKey enrols a key for a user and reports whether it is their
// first, which is when they need recovery codes.
func (s *Store) AddSecurityKey(username string, k SecurityKey) (first bool, err error) {
	k.Name = strings.TrimSpace(k.Name)
	if err := ValidKeyName(k.Name); err != nil {
		return false, err
	}
	if len(k.CredentialID) == 0 || len(k.PublicKey) == 0 {
		return false, errors.New("a security key needs a credential id and a public key")
	}
	for _, t := range k.Transports {
		if strings.ContainsAny(t, ", ") || len(t) > 32 {
			return false, fmt.Errorf("invalid transport %q", t)
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer rollback(tx)

	id, err := mustUserID(tx, username)
	if err != nil {
		return false, err
	}
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM security_keys WHERE user_id = ?`, id).Scan(&n); err != nil {
		return false, fmt.Errorf("count security keys for %s: %w", username, err)
	}
	if n >= maxKeysPerUser {
		return false, fmt.Errorf("%s already has %d security keys; remove one first", username, n)
	}
	var taken int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM security_keys WHERE credential_id = ?`, k.CredentialID).Scan(&taken); err != nil {
		return false, fmt.Errorf("look up security key: %w", err)
	}
	if taken > 0 {
		return false, ErrKeyExists
	}
	aaguid := k.AAGUID
	if aaguid == nil {
		aaguid = []byte{}
	}
	if _, err := tx.Exec(`
INSERT INTO security_keys (credential_id, user_id, name, public_key, sign_count, aaguid, transports,
                           backup_eligible, backup_state, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		k.CredentialID, id, k.Name, k.PublicKey, int64(k.SignCount), aaguid, strings.Join(k.Transports, ","),
		k.BackupEligible, k.BackupState, s.now().Unix()); err != nil {
		return false, fmt.Errorf("add security key for %s: %w", username, err)
	}
	return n == 0, tx.Commit()
}

// SecurityKeys lists a user's keys, oldest first.
func (s *Store) SecurityKeys(username string) ([]SecurityKey, error) {
	id, err := mustUserID(s.db, username)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`
SELECT id, name, credential_id, public_key, sign_count, aaguid, transports, backup_eligible, backup_state,
       created_at, last_used_at
FROM security_keys WHERE user_id = ? ORDER BY id`, id)
	if err != nil {
		return nil, fmt.Errorf("list security keys for %s: %w", username, err)
	}
	defer rows.Close()
	var out []SecurityKey
	for rows.Next() {
		var (
			k               SecurityKey
			count           int64
			transports      string
			created, lastUs int64
		)
		if err := rows.Scan(&k.ID, &k.Name, &k.CredentialID, &k.PublicKey, &count, &k.AAGUID, &transports,
			&k.BackupEligible, &k.BackupState, &created, &lastUs); err != nil {
			return nil, fmt.Errorf("list security keys for %s: %w", username, err)
		}
		k.SignCount = uint32(count)
		if transports != "" {
			k.Transports = strings.Split(transports, ",")
		}
		k.CreatedAt, k.LastUsedAt = fromUnix(created), fromUnix(lastUs)
		out = append(out, k)
	}
	return out, rows.Err()
}

// RecordKeyUse saves what a successful sign-in with a key changed: its
// counter, its backup state, and when it was used.
func (s *Store) RecordKeyUse(username string, credentialID []byte, signCount uint32, backupState bool) error {
	res, err := s.db.Exec(`
UPDATE security_keys SET sign_count = ?, backup_state = ?, last_used_at = ?
WHERE credential_id = ? AND user_id = (SELECT id FROM users WHERE username = ?)`,
		int64(signCount), backupState, s.now().Unix(), credentialID, username)
	if err != nil {
		return fmt.Errorf("record security key use for %s: %w", username, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNoSuchKey
	}
	return nil
}

// RemoveSecurityKey removes one of a user's keys, by its ID, and returns it.
// Taking away the last one takes the recovery codes with it: they stand in
// for a key, and with none there is nothing for them to stand in for. It also
// ends every session, access token and connected client the user has, as
// SetPassword does: a key is removed because it was lost, and whoever has it
// may be signed in with it. The caller signs the remover back in.
func (s *Store) RemoveSecurityKey(username string, id int64) (SecurityKey, error) {
	return s.removeSecurityKey(username, id, false)
}

// RemoveSecurityKeyKeepingOne is RemoveSecurityKey for a user a key is
// required of: it refuses, with ErrLastKey, to take away their only one. The
// count is checked in the same transaction as the removal, so two removals at
// once can't each leave the other's key as the last and both go.
func (s *Store) RemoveSecurityKeyKeepingOne(username string, id int64) (SecurityKey, error) {
	return s.removeSecurityKey(username, id, true)
}

func (s *Store) removeSecurityKey(username string, id int64, keepOne bool) (SecurityKey, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return SecurityKey{}, err
	}
	defer rollback(tx)
	uid, err := mustUserID(tx, username)
	if err != nil {
		return SecurityKey{}, err
	}
	var k SecurityKey
	err = tx.QueryRow(`SELECT id, name FROM security_keys WHERE id = ? AND user_id = ?`, id, uid).Scan(&k.ID, &k.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return SecurityKey{}, ErrNoSuchKey
	}
	if err != nil {
		return SecurityKey{}, fmt.Errorf("look up security key: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM security_keys WHERE id = ?`, id); err != nil {
		return SecurityKey{}, fmt.Errorf("remove security key: %w", err)
	}
	var left int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM security_keys WHERE user_id = ?`, uid).Scan(&left); err != nil {
		return SecurityKey{}, fmt.Errorf("count security keys for %s: %w", username, err)
	}
	if left == 0 && keepOne {
		return SecurityKey{}, ErrLastKey // rolled back: the key stays
	}
	if left == 0 {
		if _, err := tx.Exec(`DELETE FROM recovery_codes WHERE user_id = ?`, uid); err != nil {
			return SecurityKey{}, fmt.Errorf("remove recovery codes for %s: %w", username, err)
		}
	}
	if err := endUserAccess(tx, uid, username); err != nil {
		return SecurityKey{}, err
	}
	return k, tx.Commit()
}

// SetRequire2FA requires a security key of one user, or stops requiring it.
// It changes nothing about their sessions: someone required to enrol keeps
// signing in with their password, and the gateway holds them to the account
// page until they have a key.
func (s *Store) SetRequire2FA(username string, on bool) error {
	res, err := s.db.Exec(`UPDATE users SET require_2fa = ? WHERE username = ?`, on, username)
	if err != nil {
		return fmt.Errorf("update %s: %w", username, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return fmt.Errorf("%w: %s", ErrNoSuchUser, username)
	}
	return nil
}

// ResetSecondFactor deletes a user's security keys and recovery codes, then
// ends every session, access token and connected client they have, as
// endUserAccess does for a password change: whoever had the key may be
// signed in with it. It reports how many keys, sessions and tokens went.
func (s *Store) ResetSecondFactor(username string) (keys, sessions, tokens int, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, 0, err
	}
	defer rollback(tx)
	id, err := mustUserID(tx, username)
	if err != nil {
		return 0, 0, 0, err
	}
	if err := tx.QueryRow(`SELECT COUNT(*) FROM security_keys WHERE user_id = ?`, id).Scan(&keys); err != nil {
		return 0, 0, 0, fmt.Errorf("count security keys for %s: %w", username, err)
	}
	if err := tx.QueryRow(`SELECT COUNT(*) FROM sessions WHERE user_id = ? AND parent_hash = '' AND expires_at > ?`,
		id, s.now().Unix()).Scan(&sessions); err != nil {
		return 0, 0, 0, fmt.Errorf("count sessions for %s: %w", username, err)
	}
	if err := tx.QueryRow(`SELECT COUNT(*) FROM access_tokens WHERE user_id = ? AND (expires_at = 0 OR expires_at > ?)`,
		id, s.now().Unix()).Scan(&tokens); err != nil {
		return 0, 0, 0, fmt.Errorf("count access tokens for %s: %w", username, err)
	}
	if _, err := tx.Exec(`DELETE FROM security_keys WHERE user_id = ?`, id); err != nil {
		return 0, 0, 0, fmt.Errorf("remove security keys for %s: %w", username, err)
	}
	if _, err := tx.Exec(`DELETE FROM recovery_codes WHERE user_id = ?`, id); err != nil {
		return 0, 0, 0, fmt.Errorf("remove recovery codes for %s: %w", username, err)
	}
	if err := endUserAccess(tx, id, username); err != nil {
		return 0, 0, 0, err
	}
	return keys, sessions, tokens, tx.Commit()
}

// RecoveryCodeCount is how many recovery codes a user is given at a time.
const RecoveryCodeCount = 10

// recoveryAlphabet leaves out what reads as something else: 0 and o, 1, i
// and l.
const recoveryAlphabet = "23456789abcdefghjkmnpqrstuvwxyz"

// recoveryLen is each code's length: 10 of 31 symbols is about 49 bits,
// which argon2id puts far beyond guessing from a stolen auth.db, and the
// throttle far beyond guessing at the sign-in page.
const recoveryLen = 10

// RecoveryParams hash recovery codes. They are lighter than a password's:
// a code is random, not chosen, so the hash only has to slow a search of
// 2^49 down, and a sign-in may check all ten. Tests lower them further.
var RecoveryParams = Params{Memory: 16 * 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}

// FormatRecoveryCode shows a code in two groups of five, for reading off a
// screen and typing back.
func FormatRecoveryCode(code string) string {
	if len(code) != recoveryLen {
		return code
	}
	return code[:5] + "-" + code[5:]
}

// normalRecoveryCode is a typed code as it was issued: lower case, without
// the hyphen or any spaces.
func normalRecoveryCode(s string) string {
	s = strings.ToLower(s)
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, s)
}

func newRecoveryCode() (string, error) {
	var b strings.Builder
	max := big.NewInt(int64(len(recoveryAlphabet)))
	for range recoveryLen {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", fmt.Errorf("generate recovery code: %w", err)
		}
		b.WriteByte(recoveryAlphabet[n.Int64()])
	}
	return b.String(), nil
}

// NewRecoveryCodes replaces a user's recovery codes with RecoveryCodeCount
// new ones and returns them. They are never stored and can't be shown again.
func (s *Store) NewRecoveryCodes(username string) ([]string, error) {
	codes := make([]string, RecoveryCodeCount)
	hashes := make([]string, RecoveryCodeCount)
	for i := range codes {
		c, err := newRecoveryCode()
		if err != nil {
			return nil, err
		}
		h, err := HashPassword(c, RecoveryParams)
		if err != nil {
			return nil, err
		}
		codes[i], hashes[i] = c, h
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer rollback(tx)
	id, err := mustUserID(tx, username)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM recovery_codes WHERE user_id = ?`, id); err != nil {
		return nil, fmt.Errorf("replace recovery codes for %s: %w", username, err)
	}
	now := s.now().Unix()
	for _, h := range hashes {
		if _, err := tx.Exec(`INSERT INTO recovery_codes (user_id, code_hash, created_at) VALUES (?, ?, ?)`, id, h, now); err != nil {
			return nil, fmt.Errorf("store recovery codes for %s: %w", username, err)
		}
	}
	return codes, tx.Commit()
}

// RecoveryCodesLeft is how many unused recovery codes a user has.
func (s *Store) RecoveryCodesLeft(username string) (int, error) {
	id, err := mustUserID(s.db, username)
	if err != nil {
		return 0, err
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM recovery_codes WHERE user_id = ?`, id).Scan(&n); err != nil {
		return 0, fmt.Errorf("count recovery codes for %s: %w", username, err)
	}
	return n, nil
}

// UseRecoveryCode spends one of a user's recovery codes, and reports how
// many are left. A code works once: its row goes in the same step that
// accepts it.
func (s *Store) UseRecoveryCode(username, code string) (left int, err error) {
	code = normalRecoveryCode(code)
	id, err := mustUserID(s.db, username)
	if err != nil {
		return 0, err
	}
	if len(code) != recoveryLen {
		return 0, ErrBadRecoveryCode
	}
	rows, err := s.db.Query(`SELECT id, code_hash FROM recovery_codes WHERE user_id = ?`, id)
	if err != nil {
		return 0, fmt.Errorf("load recovery codes for %s: %w", username, err)
	}
	type stored struct {
		id   int64
		hash string
	}
	var all []stored
	for rows.Next() {
		var c stored
		if err := rows.Scan(&c.id, &c.hash); err != nil {
			rows.Close()
			return 0, fmt.Errorf("load recovery codes for %s: %w", username, err)
		}
		all = append(all, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	// The store has one connection: the cursor goes before the next query.
	rows.Close()

	match := int64(0)
	for _, c := range all {
		ok, err := VerifyPassword(code, c.hash)
		if err != nil {
			return 0, fmt.Errorf("recovery code hash for %s: %w", username, err)
		}
		if ok {
			match = c.id
			break
		}
	}
	if match == 0 {
		return 0, ErrBadRecoveryCode
	}
	res, err := s.db.Exec(`DELETE FROM recovery_codes WHERE id = ?`, match)
	if err != nil {
		return 0, fmt.Errorf("spend recovery code for %s: %w", username, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return 0, err
	} else if n == 0 {
		// Spent by a sign-in that got there first.
		return 0, ErrBadRecoveryCode
	}
	return s.RecoveryCodesLeft(username)
}
