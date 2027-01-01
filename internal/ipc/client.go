package ipc

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"time"

	"github.com/sroberts/outpost/internal/backup"
	"github.com/sroberts/outpost/internal/gateway"
	"github.com/sroberts/outpost/internal/supervisor"
)

// ErrNoDaemon means nothing is listening on the socket.
var ErrNoDaemon = errors.New("no outpost daemon is running")

// Client talks to the daemon over its Unix socket.
type Client struct {
	path string
	// timeout overrides the per-command budget when non-zero. Tests set it;
	// normal use takes the budget from the command itself.
	timeout time.Duration
}

// NewClient returns a client for the socket at path.
func NewClient(path string) *Client {
	return &Client{path: path}
}

// budget is how long this client waits for a reply to req.
func (c *Client) budget(req Request) time.Duration {
	if c.timeout > 0 {
		return c.timeout
	}
	return Timeout(req.Command)
}

// Available reports whether a daemon is accepting connections.
func (c *Client) Available() bool {
	if _, err := os.Stat(c.path); err != nil {
		return false
	}
	conn, err := net.DialTimeout("unix", c.path, time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// do sends one request and returns the daemon's response.
func (c *Client) do(req Request) (Response, error) {
	conn, err := net.DialTimeout("unix", c.path, 2*time.Second)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || isConnRefused(err) {
			return Response{}, ErrNoDaemon
		}
		return Response{}, fmt.Errorf("connect to %s: %w", c.path, err)
	}
	defer conn.Close()
	budget := c.budget(req)
	_ = conn.SetDeadline(time.Now().Add(budget))

	body, err := json.Marshal(req)
	if err != nil {
		return Response{}, err
	}
	if _, err := conn.Write(body); err != nil {
		return Response{}, fmt.Errorf("send request: %w", err)
	}
	// Signal end-of-request so the daemon's ReadAll returns.
	if uc, ok := conn.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}

	var resp Response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		if err == io.EOF {
			return Response{}, fmt.Errorf("daemon closed the connection without replying")
		}
		// A deadline here says the daemon is slow, not that it is broken, and
		// for a transfer the work is very likely still running and will still
		// finish. Saying "failed" would be a lie the operator acts on.
		if errors.Is(err, os.ErrDeadlineExceeded) {
			if Timeout(req.Command) == TransferTimeout {
				return Response{}, fmt.Errorf(
					"%s: no reply after %s; the daemon may still be working — check `outpost logs %s --events`",
					req.Command, budget, req.Service)
			}
			return Response{}, fmt.Errorf("%s: the daemon did not reply within %s", req.Command, budget)
		}
		return Response{}, fmt.Errorf("read response: %w", err)
	}
	if !resp.OK {
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}

// DaemonVersion returns the running daemon's build identity.
func (c *Client) DaemonVersion() (string, error) {
	resp, err := c.do(Request{Command: CmdPing})
	return resp.Version, err
}

// DaemonIdentity says which run of the daemon answered a ping. PID and Started
// are zero for a daemon too old to report them.
type DaemonIdentity struct {
	Version string
	PID     int
	Started time.Time
}

// Identity returns the running daemon's identity.
func (c *Client) Identity() (DaemonIdentity, error) {
	resp, err := c.do(Request{Command: CmdPing})
	if err != nil {
		return DaemonIdentity{}, err
	}
	return DaemonIdentity{Version: resp.Version, PID: resp.PID, Started: resp.Started}, nil
}

// DaemonConfig returns the fingerprint of the config the daemon started
// with. A daemon from before fingerprints existed reports "".
func (c *Client) DaemonConfig() (string, error) {
	resp, err := c.do(Request{Command: CmdPing})
	return resp.Config, err
}

// List returns every service the daemon knows about.
func (c *Client) List() ([]supervisor.ServiceStatus, error) {
	resp, err := c.do(Request{Command: CmdList})
	return resp.Services, err
}

// Status returns one service's detail.
func (c *Client) Status(name string) (supervisor.ServiceStatus, error) {
	resp, err := c.do(Request{Command: CmdStatus, Service: name})
	if err != nil {
		return supervisor.ServiceStatus{}, err
	}
	if resp.Status == nil {
		return supervisor.ServiceStatus{}, fmt.Errorf("daemon returned no status for %q", name)
	}
	return *resp.Status, nil
}

// Start, Stop and Restart act on one service.
func (c *Client) Start(name string) (string, error) {
	resp, err := c.do(Request{Command: CmdStart, Service: name})
	return resp.Message, err
}

func (c *Client) Stop(name string) (string, error) {
	resp, err := c.do(Request{Command: CmdStop, Service: name})
	return resp.Message, err
}

func (c *Client) Restart(name string) (string, error) {
	resp, err := c.do(Request{Command: CmdRestart, Service: name})
	return resp.Message, err
}

// Forget clears the record and history of a service whose manifest is gone.
func (c *Client) Forget(name string) (string, error) {
	resp, err := c.do(Request{Command: CmdForget, Service: name})
	return resp.Message, err
}

// Apply reloads manifests and reconciles.
func (c *Client) Apply() ([]supervisor.ServiceStatus, error) {
	resp, err := c.do(Request{Command: CmdApply})
	return resp.Services, err
}

// Events returns recent activity, newest first.
func (c *Client) Events(service string, limit int) ([]supervisor.EventRecord, error) {
	resp, err := c.do(Request{Command: CmdEvents, Service: service, Limit: limit})
	return resp.Events, err
}

// Backup archives one service, or every service when name is empty.
func (c *Client) Backup(name string) ([]backup.Archive, string, error) {
	resp, err := c.do(Request{Command: CmdBackup, Service: name})
	return resp.Archives, resp.Message, err
}

// Restore replaces a service's storage from an archive. An empty timestamp
// selects the most recent one.
func (c *Client) Restore(name, timestamp string) (string, error) {
	resp, err := c.do(Request{Command: CmdRestore, Service: name, Timestamp: timestamp})
	return resp.Message, err
}

// PruneBackups removes the archives policy doesn't keep, for one service or
// every one when name is empty. With dryRun it only reports what would go.
func (c *Client) PruneBackups(name string, policy backup.Policy, dryRun bool) ([]backup.Pruned, error) {
	resp, err := c.do(Request{Command: CmdPrune, Service: name, Prune: &PruneRequest{Policy: policy, DryRun: dryRun}})
	return resp.Pruned, err
}

// RestoreTo unpacks one of a service's archives into dir, an absolute path
// that's empty or not yet there, leaving the service as it is. An empty
// timestamp takes the newest.
func (c *Client) RestoreTo(name, timestamp, dir string) (string, error) {
	resp, err := c.do(Request{Command: CmdRestoreTo, Service: name, Timestamp: timestamp, Dir: dir})
	return resp.Message, err
}

// VerifyBackups reads back each archive of one service, or of every one when
// name is empty, and checks it against its sidecar.
func (c *Client) VerifyBackups(name string) ([]backup.Verified, error) {
	resp, err := c.do(Request{Command: CmdVerify, Service: name})
	return resp.Verified, err
}

// Backups lists a service's archives, newest first.
func (c *Client) Backups(name string) ([]backup.Archive, error) {
	resp, err := c.do(Request{Command: CmdBackups, Service: name})
	return resp.Archives, err
}

// UserAdd creates a user. An empty password creates one who can't log in yet.
func (c *Client) UserAdd(r UserRequest) (string, error) {
	resp, err := c.do(Request{Command: CmdUserAdd, User: &r})
	return resp.Message, err
}

// UserPasswd sets a user's password.
func (c *Client) UserPasswd(username, password string) (string, error) {
	resp, err := c.do(Request{Command: CmdUserPasswd, User: &UserRequest{Username: username, Password: password}})
	return resp.Message, err
}

// UserRemove deletes a user.
func (c *Client) UserRemove(username string) (string, error) {
	resp, err := c.do(Request{Command: CmdUserRemove, User: &UserRequest{Username: username}})
	return resp.Message, err
}

// UserList returns every user.
func (c *Client) UserList() ([]UserInfo, error) {
	resp, err := c.do(Request{Command: CmdUserList})
	return resp.Users, err
}

// UserGroups adds and removes a user's group memberships.
func (c *Client) UserGroups(username string, add, remove []string) (string, error) {
	resp, err := c.do(Request{Command: CmdUserGroups,
		User: &UserRequest{Username: username, AddGroups: add, RemoveGroups: remove}})
	return resp.Message, err
}

// UserDisable and UserEnable turn a user's access off and on.
func (c *Client) UserDisable(username string) (string, error) {
	resp, err := c.do(Request{Command: CmdUserDisable, User: &UserRequest{Username: username}})
	return resp.Message, err
}

func (c *Client) UserEnable(username string) (string, error) {
	resp, err := c.do(Request{Command: CmdUserEnable, User: &UserRequest{Username: username}})
	return resp.Message, err
}

// UserAdmin grants or revokes admin.
func (c *Client) UserAdmin(username string, admin bool) (string, error) {
	resp, err := c.do(Request{Command: CmdUserAdmin, User: &UserRequest{Username: username, Admin: admin}})
	return resp.Message, err
}

// UserTailnet links a Tailscale login to a user; "" unlinks.
func (c *Client) UserTailnet(username, login string) (string, error) {
	resp, err := c.do(Request{Command: CmdUserTailnet, User: &UserRequest{Username: username, TailnetLogin: login}})
	return resp.Message, err
}

// User2FAReset removes a user's security keys and recovery codes and ends
// every session and access token they have.
func (c *Client) User2FAReset(username string) (string, error) {
	resp, err := c.do(Request{Command: CmdUser2FAReset, User: &UserRequest{Username: username}})
	return resp.Message, err
}

// User2FARequire requires a security key of a user, or stops requiring it.
func (c *Client) User2FARequire(username string, on bool) (string, error) {
	resp, err := c.do(Request{Command: CmdUser2FARequire, User: &UserRequest{Username: username, Require2FA: on}})
	return resp.Message, err
}

// UserLogout ends every session a user has.
func (c *Client) UserLogout(username string) (string, error) {
	resp, err := c.do(Request{Command: CmdUserLogout, User: &UserRequest{Username: username}})
	return resp.Message, err
}

// UserSignIns lists a user's sign-ins, most recently used first.
func (c *Client) UserSignIns(username string) ([]SignInInfo, error) {
	resp, err := c.do(Request{Command: CmdUserSignIns, User: &UserRequest{Username: username}})
	return resp.SignIns, err
}

// UserInvite adds someone with no password and returns their invite link,
// or a new link for someone added who hasn't chosen a password. Naming
// someone who exists along with details about them is refused.
func (c *Client) UserInvite(r UserRequest) (string, LinkInfo, error) {
	resp, err := c.do(Request{Command: CmdUserInvite, User: &r})
	return resp.Message, linkOf(resp), err
}

// UserResetLink returns a link a user can choose a new password with.
func (c *Client) UserResetLink(username string) (string, LinkInfo, error) {
	return c.UserReset(UserRequest{Username: username})
}

// UserReset is UserResetLink with the rest of the request: Send emails
// the link to them too.
func (c *Client) UserReset(r UserRequest) (string, LinkInfo, error) {
	resp, err := c.do(Request{Command: CmdUserResetLink, User: &r})
	return resp.Message, linkOf(resp), err
}

// UserEdit changes a user's display name, email or both; nil leaves one as
// it is.
func (c *Client) UserEdit(username string, displayName, email *string) (string, error) {
	resp, err := c.do(Request{Command: CmdUserEdit,
		User: &UserRequest{Username: username, SetDisplayName: displayName, SetEmail: email}})
	return resp.Message, err
}

func linkOf(resp Response) LinkInfo {
	if resp.Link == nil {
		return LinkInfo{}
	}
	return *resp.Link
}

// AuthRotateKey replaces the identity-token signing key.
func (c *Client) AuthRotateKey() (string, error) {
	resp, err := c.do(Request{Command: CmdAuthRotate})
	return resp.Message, err
}

// TokenCreate issues an access token. It returns the secret, which nothing will
// ever say again, what was created, and any warning the daemon has about it.
func (c *Client) TokenCreate(r TokenRequest) (string, TokenInfo, string, error) {
	resp, err := c.do(Request{Command: CmdTokenCreate, AccessToken: &r})
	if err != nil {
		return "", TokenInfo{}, "", err
	}
	if resp.Secret == "" || len(resp.Tokens) != 1 {
		return "", TokenInfo{}, "", errors.New("daemon returned no token")
	}
	return resp.Secret, resp.Tokens[0], resp.Message, nil
}

// TokenList returns one user's access tokens, or everyone's for "".
func (c *Client) TokenList(username string) ([]TokenInfo, error) {
	resp, err := c.do(Request{Command: CmdTokenList, AccessToken: &TokenRequest{Username: username}})
	return resp.Tokens, err
}

// TokenRevoke ends one access token.
func (c *Client) TokenRevoke(id int64) (string, error) {
	resp, err := c.do(Request{Command: CmdTokenRevoke, AccessToken: &TokenRequest{ID: id}})
	return resp.Message, err
}

// TokenClients returns one user's connected OAuth clients, or everyone's
// for "".
func (c *Client) TokenClients(username string) ([]ClientInfo, error) {
	resp, err := c.do(Request{Command: CmdTokenClients, AccessToken: &TokenRequest{Username: username}})
	return resp.Clients, err
}

// TokenRevokeClient disconnects one OAuth client, ending its grant and its
// access tokens.
func (c *Client) TokenRevokeClient(id int64) (string, error) {
	resp, err := c.do(Request{Command: CmdTokenRevokeClient, AccessToken: &TokenRequest{ID: id}})
	return resp.Message, err
}

// SecretList returns every secret, without values.
func (c *Client) SecretList() ([]SecretInfo, error) {
	resp, err := c.do(Request{Command: CmdSecretList})
	return resp.Secrets, err
}

// SecretSet creates a secret, or rotates the value of one that exists.
func (c *Client) SecretSet(name, env, value string) (string, error) {
	resp, err := c.do(Request{Command: CmdSecretSet, Secret: &SecretRequest{Name: name, Env: env, Value: value}})
	return resp.Message, err
}

// SecretRemove deletes a secret and its bindings.
func (c *Client) SecretRemove(name string) (string, error) {
	resp, err := c.do(Request{Command: CmdSecretRemove, Secret: &SecretRequest{Name: name}})
	return resp.Message, err
}

// SecretBind hands a secret to a service, or to every service for "".
func (c *Client) SecretBind(name, service string) (string, error) {
	resp, err := c.do(Request{Command: CmdSecretBind, Secret: &SecretRequest{Name: name, Service: service, Global: service == ""}})
	return resp.Message, err
}

// SecretUnbind takes a secret from a service, or its every-service binding for "".
func (c *Client) SecretUnbind(name, service string) (string, error) {
	resp, err := c.do(Request{Command: CmdSecretUnbind, Secret: &SecretRequest{Name: name, Service: service, Global: service == ""}})
	return resp.Message, err
}

// GatewayStatus reports the gateway's addresses and routes.
func (c *Client) GatewayStatus() (gateway.Status, error) {
	resp, err := c.do(Request{Command: CmdGatewayStatus})
	if err != nil {
		return gateway.Status{}, err
	}
	if resp.Gateway == nil {
		return gateway.Status{}, errors.New("daemon returned no gateway status")
	}
	return *resp.Gateway, nil
}

// isConnRefused reports whether dialing failed because nothing is listening,
// which is a stale socket rather than a real error worth surfacing.
//
// net.DialTimeout wraps every failure in *net.OpError, so matching on that type
// would swallow genuine errors — an over-long socket path or a non-socket file
// would both be reported as "no daemon is running". Match the specific errno.
func isConnRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ENOENT) ||
		errors.Is(err, os.ErrNotExist)
}
