// Package ipc carries CLI requests to the running Outpost daemon over a local
// Unix socket (§12), so the CLI, the TUI and future integrations all go through
// internal/supervisor's public API instead of duplicating its logic.
//
// The wire format is one JSON request per connection and one JSON response
// back. That is enough for the control commands; log following stays a direct
// file read on the client side, since streaming it would need a framed
// protocol for no practical gain on a single-machine socket. The exception is
// watch, which answers with newline-delimited responses for as long as the
// client stays, so a TUI hears of a change instead of polling for it.
package ipc

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/sroberts/outpost/internal/ai"
	"github.com/sroberts/outpost/internal/applog"
	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/backup"
	"github.com/sroberts/outpost/internal/bus"
	"github.com/sroberts/outpost/internal/gateway"
	"github.com/sroberts/outpost/internal/mail"
	"github.com/sroberts/outpost/internal/supervisor"
	"github.com/sroberts/outpost/internal/tasks"
)

// Request commands.
const (
	CmdList    = "list"
	CmdStatus  = "status"
	CmdStart   = "start"
	CmdStop    = "stop"
	CmdRestart = "restart"
	CmdForget  = "forget"
	CmdApply   = "apply"
	CmdEvents  = "events"
	CmdPing    = "ping"
	CmdBackup  = "backup"
	CmdRestore = "restore"
	CmdBackups = "backups"
	// CmdPrune removes the archives a retention policy doesn't keep.
	CmdPrune = "backups.prune"
	// CmdVerify reads archives back and checks them against their sidecars.
	CmdVerify = "backups.verify"
	// CmdRestoreTo unpacks an archive into a directory of its own, leaving
	// the service alone.
	CmdRestoreTo = "restore.to"
	// CmdStats reports usage from the sampler; CmdWatch streams the service
	// list as it changes, the one command that answers with more than one
	// response.
	CmdStats = "stats"
	CmdWatch = "watch"

	CmdUserAdd     = "user.add"
	CmdUserPasswd  = "user.passwd"
	CmdUserRemove  = "user.rm"
	CmdUserList    = "user.list"
	CmdUserGroups  = "user.groups"
	CmdUserDisable = "user.disable"
	CmdUserEnable  = "user.enable"
	CmdUserLogout  = "user.logout"
	CmdUserAdmin   = "user.admin"
	CmdUserSignIns = "user.sessions"
	CmdUserTailnet = "user.tailnet"
	CmdAuthRotate  = "auth.rotate-key"
	// CmdUserInvite adds someone with no password and makes their invite
	// link, or makes a new one for someone added who hasn't used theirs;
	// CmdUserResetLink makes a password reset link; CmdUserEdit changes a
	// name or email. The links come back in Response.Link.
	CmdUserInvite    = "user.invite"
	CmdUserResetLink = "user.reset-link"
	CmdUserEdit      = "user.edit"

	// CmdUser2FAReset takes away a user's security keys and recovery codes
	// and ends their access; CmdUser2FARequire sets or clears whether they
	// need a key.
	CmdUser2FAReset   = "user.2fa.reset"
	CmdUser2FARequire = "user.2fa.require"

	CmdTokenCreate = "token.create"
	CmdTokenList   = "token.list"
	CmdTokenRevoke = "token.revoke"
	// CmdTokenClients lists OAuth clients' grants, and CmdTokenRevokeClient
	// ends one.
	CmdTokenClients      = "token.clients"
	CmdTokenRevokeClient = "token.revoke-client"

	CmdGatewayStatus = "gateway.status"

	CmdSecretList   = "secret.list"
	CmdSecretSet    = "secret.set"
	CmdSecretRemove = "secret.rm"
	CmdSecretBind   = "secret.bind"
	CmdSecretUnbind = "secret.unbind"

	CmdAIStatus     = "ai.status"
	CmdAISet        = "ai.set"
	CmdAIReset      = "ai.reset"
	CmdAITest       = "ai.test"
	CmdAIRegenerate = "ai.regenerate"
	CmdAIApps       = "ai.apps"
	CmdAIAppsReset  = "ai.apps-reset"
	CmdAIKey        = "ai.key"

	CmdMailStatus      = "mail.status"
	CmdMailAccount     = "mail.account"
	CmdMailCheck       = "mail.check"
	CmdMailAliasAdd    = "mail.alias-add"
	CmdMailAliasRemove = "mail.alias-rm"
	CmdMailSend        = "mail.send"
	CmdMailRegenerate  = "mail.regenerate"

	CmdExposureSet      = "exposure.set"
	CmdExposureReset    = "exposure.reset"
	CmdExposureMCP      = "exposure.mcp"
	CmdExposureMCPReset = "exposure.mcp-reset"
	// CmdAccessSet sets who may open an app, over its manifest's allow;
	// CmdAccessReset goes back to the manifest's.
	CmdAccessSet   = "access.set"
	CmdAccessReset = "access.reset"

	CmdBusStreams   = "bus.streams"
	CmdBusEvents    = "bus.events"
	CmdBusTail      = "bus.tail"
	CmdBusConsumers = "bus.consumers"
	CmdBusDLQList   = "bus.dlq.list"
	CmdBusDLQReplay = "bus.dlq.replay"
	CmdBusPublish   = "bus.publish"

	// CmdTaskRun streams, as bus.tail does, until the run ends.
	CmdTaskRun = "task.run"
	// The rest work on the task files, and the record of runs.
	CmdTaskList   = "task.list"
	CmdTaskShow   = "task.show"
	CmdTaskAdd    = "task.add"
	CmdTaskEnable = "task.enable"
	CmdTaskRemove = "task.rm"
	CmdTaskRuns   = "task.runs"
	CmdTaskPast   = "task.past"
)

// Timeouts. Most commands are near-instant queries against the supervisor's
// in-memory state, so a short bound is the right way to notice a wedged
// daemon. Backup and restore are different in kind: they copy a service's
// entire storage directory, and how long that takes is a property of how much
// data the operator has, not of whether anything is wrong.
const (
	// RequestTimeout bounds an ordinary command.
	RequestTimeout = 30 * time.Second
	// TransferTimeout bounds one that moves a service's data. Generous on
	// purpose: cutting a working backup off partway through and reporting a
	// failure is far worse than waiting.
	TransferTimeout = 2 * time.Hour
	// AITestTimeout bounds ai.test. The first request to a model Ollama
	// hasn't loaded waits while it loads, which for a large one is minutes.
	AITestTimeout = 3 * time.Minute
)

// Timeout returns how long the given command is allowed to take.
func Timeout(command string) time.Duration {
	switch command {
	case CmdBackup, CmdRestore, CmdPrune, CmdVerify, CmdRestoreTo:
		// A prune is quick, but it waits its turn behind any backup the
		// loop is running. A verify reads every archive back in full.
		return TransferTimeout
	case CmdAITest:
		return AITestTimeout
	default:
		return RequestTimeout
	}
}

// PruneRequest is backups.prune's arguments. The policy is the client's, read
// from config.toml as it is now, so a change to it applies without a restart.
type PruneRequest struct {
	Policy backup.Policy `json:"policy"`
	DryRun bool          `json:"dry_run,omitempty"`
}

// Request is what the CLI sends.
type Request struct {
	Command string `json:"command"`
	Service string `json:"service,omitempty"`
	Limit   int    `json:"limit,omitempty"`
	// Timestamp selects a backup for restore; empty means the newest.
	Timestamp string `json:"timestamp,omitempty"`
	// Dir is where restore.to unpacks the archive: absolute, and empty or
	// not yet there.
	Dir string `json:"dir,omitempty"`
	// Prune carries backups.prune's arguments.
	Prune *PruneRequest `json:"prune,omitempty"`
	// User carries the user.* commands' arguments. A pointer, so every other
	// request stays byte-identical on the wire.
	User *UserRequest `json:"user,omitempty"`
	// AccessToken carries the token.* commands' arguments, a pointer for the
	// same reason.
	AccessToken *TokenRequest `json:"access_token,omitempty"`
	// Secret carries the secret.* commands' arguments.
	Secret *SecretRequest `json:"secret,omitempty"`
	// AI carries the ai.* commands' arguments.
	AI *AIRequest `json:"ai,omitempty"`
	// Logs carries the logs command's arguments.
	Logs *LogsRequest `json:"logs,omitempty"`
	// Mail carries the mail.* commands' arguments.
	Mail *MailRequest `json:"mail,omitempty"`
	// Exposure carries the exposure.* commands' arguments.
	Exposure *ExposureRequest `json:"exposure,omitempty"`
	// Bus carries the bus.* commands' arguments.
	Bus *BusRequest `json:"bus,omitempty"`
	// Task carries the task.* commands' arguments.
	Task *TaskRequest `json:"task,omitempty"`
}

// UserRequest is the argument to a user.* command. Password is in clear: it
// crosses the 0600 socket, the same boundary every other command trusts, and
// the server never logs a request.
type UserRequest struct {
	Username     string   `json:"username"`
	DisplayName  string   `json:"display_name,omitempty"`
	Email        string   `json:"email,omitempty"`
	Admin        bool     `json:"admin,omitempty"`
	Password     string   `json:"password,omitempty"`
	AddGroups    []string `json:"add_groups,omitempty"`
	RemoveGroups []string `json:"remove_groups,omitempty"`
	// TailnetLogin is user.tailnet's login to link; "" unlinks.
	TailnetLogin string `json:"tailnet_login,omitempty"`
	// Require2FA is user.2fa.require's setting.
	Require2FA bool `json:"require_2fa,omitempty"`
	// SetDisplayName and SetEmail are user.edit's changes; nil leaves a
	// field as it is, and "" clears it.
	SetDisplayName *string `json:"set_display_name,omitempty"`
	SetEmail       *string `json:"set_email,omitempty"`
	// Send is user.invite's and user.reset-link's --send: email the link to
	// them too, when mail is set up.
	Send bool `json:"send,omitempty"`
}

// LinkInfo is an invite or reset link. URL is a credential until it's used
// or expires: it's shown to the admin who asked, and never logged.
type LinkInfo struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// UserInfo is a user as the CLI sees one. It has no hash fields, so nothing
// secret can leave the daemon by this route.
type UserInfo struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name,omitempty"`
	Email       string `json:"email,omitempty"`
	// EmailSelfSet is set when they chose Email themselves and no admin has
	// saved it since: until then it isn't matched to a tailnet login or
	// sent to apps.
	EmailSelfSet bool      `json:"email_self_set,omitempty"`
	Admin        bool      `json:"admin,omitempty"`
	Disabled     bool      `json:"disabled,omitempty"`
	Groups       []string  `json:"groups,omitempty"`
	HasPassword  bool      `json:"has_password"`
	CreatedAt    time.Time `json:"created_at"`
	LastLoginAt  time.Time `json:"last_login_at"`
	Sessions     int       `json:"sessions"`
	// TailnetLogin is the Tailscale login linked to the user, if any.
	TailnetLogin string `json:"tailnet_login,omitempty"`
	// SecurityKeys is how many security keys they have enrolled.
	SecurityKeys int `json:"security_keys,omitempty"`
	// Require2FA is set when a key is required of them by name;
	// KeyRequired also when [gateway] require_2fa requires it of everyone.
	Require2FA  bool `json:"require_2fa,omitempty"`
	KeyRequired bool `json:"key_required,omitempty"`
	// InviteExpiresAt is when their invite link expires, zero if they have
	// none; it may be past.
	InviteExpiresAt time.Time `json:"invite_expires_at,omitzero"`
}

// KeyWords says where a user stands with security keys, for a table:
// "2 keys", "required, 1 key", "required, none yet", or "-".
func (u UserInfo) KeyWords() string {
	n := "none yet"
	switch {
	case u.SecurityKeys == 1:
		n = "1 key"
	case u.SecurityKeys > 1:
		n = fmt.Sprintf("%d keys", u.SecurityKeys)
	}
	switch {
	case u.KeyRequired:
		return "required, " + n
	case u.SecurityKeys > 0:
		return n
	}
	return "-"
}

// AnyKeys reports whether security keys figure for anyone in users, so a
// table can leave its keys column out until they do.
func AnyKeys(users []UserInfo) bool {
	for _, u := range users {
		if u.SecurityKeys > 0 || u.KeyRequired {
			return true
		}
	}
	return false
}

// AnyEmail reports whether anyone in users has an email, so a table can
// leave its email column out until someone does.
func AnyEmail(users []UserInfo) bool {
	for _, u := range users {
		if u.Email != "" {
			return true
		}
	}
	return false
}

// EmailWords is u's email for a table, marked as the People page marks it
// when they set it themselves; "-" if they have none.
func (u UserInfo) EmailWords() string {
	switch {
	case u.Email == "":
		return "-"
	case u.EmailSelfSet:
		return u.Email + " (set by them)"
	}
	return u.Email
}

func userInfo(u auth.User, everyone bool) UserInfo {
	return UserInfo{
		Username: u.Username, DisplayName: u.DisplayName, Email: u.Email, EmailSelfSet: u.EmailSelfSet,
		Admin: u.Admin, Disabled: u.Disabled, Groups: u.Groups, HasPassword: u.HasPassword,
		CreatedAt: u.CreatedAt, LastLoginAt: u.LastLoginAt, Sessions: u.Sessions,
		TailnetLogin: u.TailnetLogin,
		SecurityKeys: u.SecurityKeys, Require2FA: u.Require2FA, KeyRequired: u.Require2FA || everyone,
		InviteExpiresAt: u.InviteExpiresAt,
	}
}

// SignInInfo is one of a user's sign-ins: a portal session and the apps
// opened under it. It carries no token or hash.
type SignInInfo struct {
	UserAgent string    `json:"user_agent,omitempty"`
	IP        string    `json:"ip,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	LastSeen  time.Time `json:"last_seen"`
	Apps      []string  `json:"apps,omitempty"`
}

// Response is what the daemon sends back. Error is set iff OK is false.
type Response struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	// Version identifies the daemon's build. Only ping sets it, which is
	// enough to catch the case that matters: a binary upgraded on disk while
	// the daemon kept running the old one.
	Version string `json:"version,omitempty"`
	// Config is the fingerprint of the config.toml the daemon started with,
	// also set only by ping, so a client can tell when the file has changed
	// since and the daemon needs a restart to apply it.
	Config string `json:"config,omitempty"`
	// PID and Started identify this run of the daemon, also set only by ping,
	// so a client waiting out a restart can tell the new daemon from the old
	// one. Started covers the PID being reused.
	PID      int                        `json:"pid,omitempty"`
	Started  time.Time                  `json:"started,omitzero"`
	Services []supervisor.ServiceStatus `json:"services,omitempty"`
	Status   *supervisor.ServiceStatus  `json:"status,omitempty"`
	Events   []supervisor.EventRecord   `json:"events,omitempty"`
	Archives []backup.Archive           `json:"archives,omitempty"`
	Pruned   []backup.Pruned            `json:"pruned,omitempty"`
	Verified []backup.Verified          `json:"verified,omitempty"`
	Message  string                     `json:"message,omitempty"`
	Users    []UserInfo                 `json:"users,omitempty"`
	Link     *LinkInfo                  `json:"link,omitempty"`
	SignIns  []SignInInfo               `json:"sign_ins,omitempty"`
	Gateway  *gateway.Status            `json:"gateway,omitempty"`
	Tokens   []TokenInfo                `json:"tokens,omitempty"`
	// Clients is token.clients' result: OAuth grants, with no secrets.
	Clients []ClientInfo `json:"clients,omitempty"`
	// Secret is a new access token, set only by token.create. It crosses the
	// 0600 socket once and the daemon keeps nothing it could be read back from.
	Secret string `json:"secret,omitempty"`
	// Secrets are secret.* results: names, variables and bindings, never a value.
	Secrets []SecretInfo `json:"secrets,omitempty"`
	// AI is ai.status's result: the models in force and what Ollama has.
	AI *ai.Overview `json:"ai,omitempty"`
	// AITest is ai.test's result.
	AITest *ai.TestResult `json:"ai_test,omitempty"`
	// Usage is stats' result, keyed by service name.
	Usage map[string]UsageInfo `json:"usage,omitempty"`
	// Logs is the logs command's result, oldest first.
	Logs []applog.Record `json:"logs,omitempty"`
	// Mail is mail.status's result; MailRoute the address mail.alias-add made.
	Mail      *MailOverview `json:"mail,omitempty"`
	MailRoute *mail.Route   `json:"mail_route,omitempty"`
	// Bus fields carry bus.* results.
	BusOverview  *bus.Overview      `json:"bus_overview,omitempty"`
	BusEvents    []bus.EventRecord  `json:"bus_events,omitempty"`
	BusEvent     *bus.EventRecord   `json:"bus_event,omitempty"`
	BusConsumers []bus.ConsumerInfo `json:"bus_consumers,omitempty"`
	BusDLQ       []bus.DLQEntry     `json:"bus_dlq,omitempty"`
	BusReplay    *bus.ReplayResult  `json:"bus_replay,omitempty"`
	BusPublish   *bus.PublishResult `json:"bus_publish,omitempty"`
	// BusPartial, with BusEvents or BusDLQ, says the browse ran out of time
	// before the oldest message: those are only the newest matches.
	BusPartial *bus.PartialError `json:"bus_partial,omitempty"`

	// Tasks is task.list's result, and the one task of task.show, .add and
	// .enable. TaskFile is its file, from task.show; TaskRuns are task.runs'.
	Tasks    []tasks.Info `json:"tasks,omitempty"`
	TaskFile string       `json:"task_file,omitempty"`
	TaskRuns []tasks.Run  `json:"task_runs,omitempty"`
	// TaskCall and TaskRun are the frames of task.run. TaskRun is
	// task.past's result too.
	TaskCall *tasks.Call `json:"task_call,omitempty"`
	TaskRun  *tasks.Run  `json:"task_run,omitempty"`
}

// errorResponse builds a failure reply.
func errorResponse(err error) Response {
	return Response{OK: false, Error: err.Error()}
}

// decodeRequest is a small helper shared by the server and its tests.
func decodeRequest(b []byte) (Request, error) {
	var req Request
	err := json.Unmarshal(b, &req)
	return req, err
}
