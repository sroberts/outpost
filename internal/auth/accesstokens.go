package auth

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// AccessTokenPrefix starts every personal access token. It is how the gateway
// tells one of its own from a bearer token that belongs to the app behind it.
const AccessTokenPrefix = "opat_"

// AccessTokenTouchEvery is how often a token's last-used time moves. Scripts
// can call far more often than anyone needs that time to be accurate, and each
// move is a database write.
const AccessTokenTouchEvery = time.Hour

// ErrNoSuchAccessToken covers a token that was never issued, has expired, was
// revoked, or belongs to a disabled user. Callers treat them all the same, and
// a client isn't told which.
var ErrNoSuchAccessToken = errors.New("no such access token")

// ErrTokenRotated is a token that has already been replaced by rotating it,
// and is only working out its grace. Rotating it again would make a second
// live replacement, worked out from the shortened lifetime.
var ErrTokenRotated = errors.New("access token already rotated")

// AccessToken is one personal access token as callers see it. It carries no
// hash and no secret.
type AccessToken struct {
	ID         int64
	Username   string
	Name       string
	Apps       []string // sorted; empty means every app the user may reach
	CreatedAt  time.Time
	ExpiresAt  time.Time // zero means never
	LastUsedAt time.Time // zero means never; up to AccessTokenTouchEvery behind
	LastUsedIP string    // the address it was last used from; "" if none was kept
	// RotatedTo is the token that replaced this one, which is then only
	// working out its grace; zero if it hasn't been rotated.
	RotatedTo int64
	// Internet marks a token made to be used from the internet, through an
	// app's Funnel, as well as on the tailnet. Only such a token is accepted
	// there, so no token made before it was asked for gains that reach. One is
	// always scoped to exactly one app and always expires.
	Internet bool
	// InternetUsedAt is when the token was first used from the internet;
	// zero means never. Only LookupAccessToken fills it in.
	InternetUsedAt time.Time
}

// Reaches reports whether the token's scope covers an app. It says nothing
// about whether the user may open the app, which is decided at each request.
func (t AccessToken) Reaches(app string) bool {
	if len(t.Apps) == 0 {
		return true
	}
	for _, a := range t.Apps {
		if a == app {
			return true
		}
	}
	return false
}

// Expired reports whether the token had run out by now.
func (t AccessToken) Expired(now time.Time) bool {
	return !t.ExpiresAt.IsZero() && !t.ExpiresAt.After(now)
}

// validTokenApp checks one entry of a token's scope. An empty name has to be
// refused, not dropped: dropping the only one would leave an empty list, which
// means every app, so a typo in a script would widen the token.
func validTokenApp(app string) error {
	if app == "" {
		return errors.New("an app name in a token's scope can't be empty")
	}
	if strings.ContainsAny(app, " ,\t") {
		return fmt.Errorf("invalid app name %q: give each app its own --app", app)
	}
	return validText("app name", app)
}

// CreateAccessToken issues a token for a user and returns its secret, which is
// never stored and can't be recovered. No apps means every app the user may
// reach. A ttl of zero means it doesn't expire.
func (s *Store) CreateAccessToken(username, name string, apps []string, ttl time.Duration) (string, AccessToken, error) {
	return s.createAccessToken(username, name, apps, ttl, false)
}

// CreateInternetAccessToken issues a token that also works from the internet,
// for one app and with an expiry. Both are required here and not only by the
// CLI, because what the internet can reach with a leaked token is the whole of
// the risk: an unscoped or everlasting one would be all of it.
func (s *Store) CreateInternetAccessToken(username, name, app string, ttl time.Duration) (string, AccessToken, error) {
	if app == "" {
		return "", AccessToken{}, errors.New("a token for the internet has to name exactly one app")
	}
	if ttl <= 0 {
		return "", AccessToken{}, errors.New("a token for the internet has to expire")
	}
	return s.createAccessToken(username, name, []string{app}, ttl, true)
}

func (s *Store) createAccessToken(username, name string, apps []string, ttl time.Duration, internet bool) (string, AccessToken, error) {
	if err := validText("token name", name); err != nil {
		return "", AccessToken{}, err
	}
	for _, app := range apps {
		if err := validTokenApp(app); err != nil {
			return "", AccessToken{}, err
		}
	}
	if ttl < 0 {
		return "", AccessToken{}, errors.New("a token's expiry has to be in the future")
	}
	tok, err := NewToken()
	if err != nil {
		return "", AccessToken{}, err
	}
	secret := AccessTokenPrefix + tok

	tx, err := s.db.Begin()
	if err != nil {
		return "", AccessToken{}, err
	}
	defer rollback(tx)

	r, err := s.getUser(tx, username)
	if err != nil {
		return "", AccessToken{}, err
	}
	// Disabling revokes a user's tokens, so one issued afterwards would be the
	// only thing outliving it.
	if r.Disabled {
		return "", AccessToken{}, fmt.Errorf("%s is disabled", username)
	}

	now := s.now()
	var expires int64
	if ttl > 0 {
		expires = now.Add(ttl).Unix()
	}
	res, err := tx.Exec(`
INSERT INTO access_tokens (token_hash, user_id, name, created_at, expires_at, internet)
VALUES (?, ?, ?, ?, ?, ?)`, HashToken(secret), r.id, name, now.Unix(), expires, internet)
	if err != nil {
		return "", AccessToken{}, fmt.Errorf("create access token: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return "", AccessToken{}, err
	}
	for _, app := range apps {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO access_token_apps (token_id, app) VALUES (?, ?)`, id, app); err != nil {
			return "", AccessToken{}, fmt.Errorf("scope access token: %w", err)
		}
	}
	t := AccessToken{ID: id, Username: username, Name: name, CreatedAt: fromUnix(now.Unix()), ExpiresAt: fromUnix(expires), Internet: internet}
	if t.Apps, err = tokenApps(tx, id); err != nil {
		return "", AccessToken{}, err
	}
	if err := tx.Commit(); err != nil {
		return "", AccessToken{}, err
	}
	return secret, t, nil
}

// LookupAccessToken returns the token a secret names and the user it belongs
// to, as they are now: the user's groups and admin bit are never a copy from
// when the token was made.
func (s *Store) LookupAccessToken(secret string) (AccessToken, User, error) {
	var (
		t                                    AccessToken
		created, expires, used, internetUsed int64
		disabled                             bool
	)
	err := s.db.QueryRow(`
SELECT t.id, u.username, u.disabled, t.name, t.created_at, t.expires_at, t.last_used_at, t.last_used_ip, t.internet, t.internet_used_at
FROM access_tokens t JOIN users u ON u.id = t.user_id
WHERE t.token_hash = ? AND (t.expires_at = 0 OR t.expires_at > ?)`, HashToken(secret), s.now().Unix()).
		Scan(&t.ID, &t.Username, &disabled, &t.Name, &created, &expires, &used, &t.LastUsedIP, &t.Internet, &internetUsed)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && disabled) {
		return AccessToken{}, User{}, ErrNoSuchAccessToken
	}
	if err != nil {
		return AccessToken{}, User{}, fmt.Errorf("look up access token: %w", err)
	}
	t.CreatedAt, t.ExpiresAt, t.LastUsedAt = fromUnix(created), fromUnix(expires), fromUnix(used)
	t.InternetUsedAt = fromUnix(internetUsed)
	if t.Apps, err = tokenApps(s.db, t.ID); err != nil {
		return AccessToken{}, User{}, err
	}
	// The user is read again apart from the token, so a disable or removal
	// that lands in between is checked here too, not served as a 500 or as a
	// request from a user who has just been shut out.
	u, err := s.GetUser(t.Username)
	if errors.Is(err, ErrNoSuchUser) || (err == nil && u.Disabled) {
		return AccessToken{}, User{}, ErrNoSuchAccessToken
	}
	if err != nil {
		return AccessToken{}, User{}, err
	}
	return t, u, nil
}

// TouchAccessToken records that a token was used, if the time recorded is due
// to move, so a busy script isn't a database write per request.
func (s *Store) TouchAccessToken(t AccessToken) error {
	return s.TouchAccessTokenFrom(t, t.LastUsedIP)
}

// TouchAccessTokenFrom is TouchAccessToken from the address ip, which is kept
// with the time. A new address moves both at once, so the address shown is
// never older than the time beside it says.
func (s *Store) TouchAccessTokenFrom(t AccessToken, ip string) error {
	now := s.now()
	if now.Sub(t.LastUsedAt) < AccessTokenTouchEvery && ip == t.LastUsedIP {
		return nil
	}
	if _, err := s.db.Exec(`UPDATE access_tokens SET last_used_at = ?, last_used_ip = ? WHERE id = ?`, now.Unix(), ip, t.ID); err != nil {
		return fmt.Errorf("touch access token: %w", err)
	}
	return nil
}

// MarkInternetUsed records that a token has been used from the internet and
// reports whether this was the first time, so the activity feed says so once
// however many requests race to be first.
func (s *Store) MarkInternetUsed(id int64) (bool, error) {
	res, err := s.db.Exec(`UPDATE access_tokens SET internet_used_at = ? WHERE id = ? AND internet_used_at = 0`, s.now().Unix(), id)
	if err != nil {
		return false, fmt.Errorf("mark access token %d used from the internet: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// ListAccessTokens returns one user's tokens, or everyone's when username is
// empty, oldest first. Expired tokens stay listed until revoked, so whoever is
// working out why a script stopped can see the reason. Tokens an OAuth grant
// issued are left out: they renew hourly, and ListGrants shows the grant.
func (s *Store) ListAccessTokens(username string) ([]AccessToken, error) {
	const cols = `
SELECT t.id, u.username, t.name, t.created_at, t.expires_at, t.last_used_at, t.last_used_ip, t.internet, t.rotated_to
FROM access_tokens t JOIN users u ON u.id = t.user_id WHERE t.grant_id = 0`
	var (
		rows *sql.Rows
		err  error
	)
	if username == "" {
		rows, err = s.db.Query(cols + ` ORDER BY t.id`)
	} else {
		if _, err := mustUserID(s.db, username); err != nil {
			return nil, err
		}
		rows, err = s.db.Query(cols+` AND u.username = ? ORDER BY t.id`, username)
	}
	if err != nil {
		return nil, fmt.Errorf("list access tokens: %w", err)
	}
	var out []AccessToken
	for rows.Next() {
		var (
			t                      AccessToken
			created, expires, used int64
		)
		if err := rows.Scan(&t.ID, &t.Username, &t.Name, &created, &expires, &used, &t.LastUsedIP, &t.Internet, &t.RotatedTo); err != nil {
			rows.Close()
			return nil, fmt.Errorf("list access tokens: %w", err)
		}
		t.CreatedAt, t.ExpiresAt, t.LastUsedAt = fromUnix(created), fromUnix(expires), fromUnix(used)
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("list access tokens: %w", err)
	}
	// The store has one connection, so the cursor must be closed before the
	// per-token queries below can run.
	rows.Close()

	for i := range out {
		if out[i].Apps, err = tokenApps(s.db, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// RevokeAccessToken ends one token and returns what it was.
func (s *Store) RevokeAccessToken(id int64) (AccessToken, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return AccessToken{}, err
	}
	defer rollback(tx)

	var t AccessToken
	err = tx.QueryRow(`
SELECT t.id, u.username, t.name FROM access_tokens t JOIN users u ON u.id = t.user_id
WHERE t.id = ?`, id).Scan(&t.ID, &t.Username, &t.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return AccessToken{}, fmt.Errorf("%w: %d", ErrNoSuchAccessToken, id)
	}
	if err != nil {
		return AccessToken{}, fmt.Errorf("look up access token %d: %w", id, err)
	}
	if _, err := tx.Exec(`DELETE FROM access_tokens WHERE id = ?`, id); err != nil {
		return AccessToken{}, fmt.Errorf("revoke access token %d: %w", id, err)
	}
	return t, tx.Commit()
}

// RevokeUserAccessToken ends one of username's own tokens, for whoever
// manages their tokens from the portal: an ID that is someone else's, or an
// OAuth grant's, is no such token, so a changed form can't reach past them.
func (s *Store) RevokeUserAccessToken(username string, id int64) (AccessToken, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return AccessToken{}, err
	}
	defer rollback(tx)

	var t AccessToken
	err = tx.QueryRow(`
SELECT t.id, u.username, t.name FROM access_tokens t JOIN users u ON u.id = t.user_id
WHERE t.id = ? AND u.username = ? AND t.grant_id = 0`, id, username).Scan(&t.ID, &t.Username, &t.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return AccessToken{}, fmt.Errorf("%w: %d", ErrNoSuchAccessToken, id)
	}
	if err != nil {
		return AccessToken{}, fmt.Errorf("look up access token %d: %w", id, err)
	}
	if _, err := tx.Exec(`DELETE FROM access_tokens WHERE id = ?`, id); err != nil {
		return AccessToken{}, fmt.Errorf("revoke access token %d: %w", id, err)
	}
	return t, tx.Commit()
}

// RotateAccessToken issues a replacement for one of username's tokens, with
// the same name, apps, reach and lifetime, and leaves the old one working for
// grace more at most, so whatever uses it can be moved across. A token that
// has expired, isn't theirs, or came from an OAuth grant is no such token;
// one already replaced is ErrTokenRotated.
// It returns the new secret, the new token, and the old one as it now is.
func (s *Store) RotateAccessToken(username string, id int64, grace time.Duration) (string, AccessToken, AccessToken, error) {
	if grace < 0 {
		return "", AccessToken{}, AccessToken{}, errors.New("a grace period can't be negative")
	}
	tok, err := NewToken()
	if err != nil {
		return "", AccessToken{}, AccessToken{}, err
	}
	secret := AccessTokenPrefix + tok

	tx, err := s.db.Begin()
	if err != nil {
		return "", AccessToken{}, AccessToken{}, err
	}
	defer rollback(tx)

	now := s.now()
	var (
		old              AccessToken
		userID           int64
		disabled         bool
		created, expires int64
		rotatedTo        int64
	)
	err = tx.QueryRow(`
SELECT t.id, u.id, u.username, u.disabled, t.name, t.created_at, t.expires_at, t.internet, t.rotated_to
FROM access_tokens t JOIN users u ON u.id = t.user_id
WHERE t.id = ? AND u.username = ? AND t.grant_id = 0 AND (t.expires_at = 0 OR t.expires_at > ?)`,
		id, username, now.Unix()).Scan(&old.ID, &userID, &old.Username, &disabled, &old.Name, &created, &expires, &old.Internet, &rotatedTo)
	if errors.Is(err, sql.ErrNoRows) {
		return "", AccessToken{}, AccessToken{}, fmt.Errorf("%w: %d", ErrNoSuchAccessToken, id)
	}
	if err != nil {
		return "", AccessToken{}, AccessToken{}, fmt.Errorf("look up access token %d: %w", id, err)
	}
	if disabled {
		return "", AccessToken{}, AccessToken{}, fmt.Errorf("%s is disabled", username)
	}
	if rotatedTo != 0 {
		return "", AccessToken{}, AccessToken{}, fmt.Errorf("%w: %d", ErrTokenRotated, id)
	}
	if old.Apps, err = tokenApps(tx, id); err != nil {
		return "", AccessToken{}, AccessToken{}, err
	}

	// The replacement lasts as long as the old one was given, from now.
	var newExpires int64
	if expires != 0 {
		newExpires = now.Unix() + (expires - created)
	}
	res, err := tx.Exec(`
INSERT INTO access_tokens (token_hash, user_id, name, created_at, expires_at, internet)
VALUES (?, ?, ?, ?, ?, ?)`, HashToken(secret), userID, old.Name, now.Unix(), newExpires, old.Internet)
	if err != nil {
		return "", AccessToken{}, AccessToken{}, fmt.Errorf("rotate access token %d: %w", id, err)
	}
	newID, err := res.LastInsertId()
	if err != nil {
		return "", AccessToken{}, AccessToken{}, err
	}
	for _, app := range old.Apps {
		if _, err := tx.Exec(`INSERT INTO access_token_apps (token_id, app) VALUES (?, ?)`, newID, app); err != nil {
			return "", AccessToken{}, AccessToken{}, fmt.Errorf("scope access token: %w", err)
		}
	}
	// Never lengthened: one due to expire within the grace keeps its date.
	until := now.Add(grace).Unix()
	if expires == 0 || expires > until {
		expires = until
	}
	if _, err := tx.Exec(`UPDATE access_tokens SET expires_at = ?, rotated_to = ? WHERE id = ?`, expires, newID, id); err != nil {
		return "", AccessToken{}, AccessToken{}, fmt.Errorf("rotate access token %d: %w", id, err)
	}
	old.CreatedAt, old.ExpiresAt, old.RotatedTo = fromUnix(created), fromUnix(expires), newID
	t := AccessToken{ID: newID, Username: old.Username, Name: old.Name, Apps: old.Apps,
		CreatedAt: fromUnix(now.Unix()), ExpiresAt: fromUnix(newExpires), Internet: old.Internet}
	if err := tx.Commit(); err != nil {
		return "", AccessToken{}, AccessToken{}, err
	}
	return secret, t, old, nil
}

// CountAccessTokens reports how many unexpired tokens a user has, so whatever
// is about to end them can say so.
func (s *Store) CountAccessTokens(username string) (int, error) {
	var n int
	err := s.db.QueryRow(`
SELECT COUNT(*) FROM access_tokens t JOIN users u ON u.id = t.user_id
WHERE u.username = ? AND (t.expires_at = 0 OR t.expires_at > ?)`, username, s.now().Unix()).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count access tokens for %s: %w", username, err)
	}
	return n, nil
}

// RevokeUserAccess ends every session and access token a user has and reports
// how many of each. Counts are of live ones only: expired rows awaiting a prune
// were already over, and reporting them as ended would overstate what this did.
func (s *Store) RevokeUserAccess(username string) (sessions, tokens int, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer rollback(tx)

	id, err := mustUserID(tx, username)
	if err != nil {
		return 0, 0, err
	}
	now := s.now().Unix()
	if err := tx.QueryRow(`SELECT COUNT(*) FROM sessions WHERE user_id = ? AND expires_at > ?`,
		id, now).Scan(&sessions); err != nil {
		return 0, 0, fmt.Errorf("count sessions for %s: %w", username, err)
	}
	if err := tx.QueryRow(`SELECT COUNT(*) FROM access_tokens WHERE user_id = ? AND (expires_at = 0 OR expires_at > ?)`,
		id, now).Scan(&tokens); err != nil {
		return 0, 0, fmt.Errorf("count access tokens for %s: %w", username, err)
	}
	if err := endUserAccess(tx, id, username); err != nil {
		return 0, 0, err
	}
	return sessions, tokens, tx.Commit()
}

// endUserAccess deletes everything that lets a user in without a password.
// Every path that shuts someone out goes through here, so a token can't outlive
// a browser session on any of them; removing a user gets the same from the
// schema's cascades.
func endUserAccess(q querier, id int64, username string) error {
	if _, err := q.Exec(`DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
		return fmt.Errorf("end sessions for %s: %w", username, err)
	}
	if _, err := q.Exec(`DELETE FROM access_tokens WHERE user_id = ?`, id); err != nil {
		return fmt.Errorf("revoke access tokens for %s: %w", username, err)
	}
	// A grant would otherwise issue fresh tokens at its next refresh.
	if _, err := q.Exec(`DELETE FROM oauth_grants WHERE user_id = ?`, id); err != nil {
		return fmt.Errorf("revoke connected clients for %s: %w", username, err)
	}
	// An invite or reset link sets a password without knowing the old one, so
	// one made before a password change mustn't still work after it.
	if _, err := q.Exec(`DELETE FROM user_links WHERE user_id = ?`, id); err != nil {
		return fmt.Errorf("revoke invite and reset links for %s: %w", username, err)
	}
	return nil
}

func tokenApps(q querier, id int64) ([]string, error) {
	rows, err := q.Query(`SELECT app FROM access_token_apps WHERE token_id = ?`, id)
	if err != nil {
		return nil, fmt.Errorf("load access token scope: %w", err)
	}
	defer rows.Close()
	var apps []string
	for rows.Next() {
		var app string
		if err := rows.Scan(&app); err != nil {
			return nil, fmt.Errorf("load access token scope: %w", err)
		}
		apps = append(apps, app)
	}
	sort.Strings(apps)
	return apps, rows.Err()
}
