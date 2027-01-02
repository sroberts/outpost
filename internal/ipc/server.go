package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/log"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/backup"
	"github.com/sroberts/outpost/internal/gateway"
	"github.com/sroberts/outpost/internal/logging"
	"github.com/sroberts/outpost/internal/secrets"
	"github.com/sroberts/outpost/internal/supervisor"
	"github.com/sroberts/outpost/internal/version"
)

// maxSocketPath is the shortest of the platform sockaddr_un limits, so the
// check behaves the same on darwin and linux.
const maxSocketPath = 104

// Server exposes a Supervisor over a Unix socket.
type Server struct {
	sup      *supervisor.Supervisor
	auth     *auth.Store
	secrets  *secrets.Store
	ai       gateway.AIModels
	mail     gateway.Mail
	bus      BusService
	tasks    TaskRunner
	files    TaskFiles
	exposure gateway.Exposure
	gateway  GatewayStatus
	stats    StatsSource
	logDir   string
	config   string
	started  time.Time
	path     string
	ln       net.Listener
	logf     func(string, ...any)
	logger   *log.Logger

	wg sync.WaitGroup
	// closing ends watch streams at Close, which would otherwise outlive the
	// listener for as long as their clients stayed.
	closing   chan struct{}
	closeOnce sync.Once
}

// Listen binds the socket at path. A socket left behind by a dead daemon is
// removed; a live one is an error rather than something to steal.
func Listen(path string, sup *supervisor.Supervisor, logf func(string, ...any)) (*Server, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	// Unix domain sockets have a hard path limit in the kernel's sockaddr_un
	// (104 bytes on darwin, 108 on linux); without this the failure surfaces as
	// a bare "bind: invalid argument".
	if len(path) >= maxSocketPath {
		return nil, fmt.Errorf("socket path %s is %d bytes, over the %d-byte limit for unix sockets",
			path, len(path), maxSocketPath)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create socket dir: %w", err)
	}

	if _, err := os.Stat(path); err == nil {
		if conn, err := net.DialTimeout("unix", path, time.Second); err == nil {
			conn.Close()
			return nil, fmt.Errorf("another outpost daemon is listening on %s", path)
		}
		// Stale socket from a daemon that did not clean up.
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("remove stale socket %s: %w", path, err)
		}
	}

	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", path, err)
	}
	// The socket controls the user's services: keep it owner-only.
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, fmt.Errorf("chmod socket: %w", err)
	}

	return &Server{sup: sup, started: time.Now(), path: path, ln: ln, logf: logf, closing: make(chan struct{})}, nil
}

// UseLogger has the server log through l, at levels and with fields, in
// place of the func Listen was given. Call it before Serve.
func (s *Server) UseLogger(l *log.Logger) { s.logger, s.logf = l, nil }

// lg is where a line goes, with kv as its fields.
func (s *Server) lg(kv ...any) logging.Line { return logging.To(s.logger, s.logf, kv...) }

// UseAuth enables the user.* and auth.* commands. Call it before Serve. It's
// a setter rather than a Listen parameter so a daemon, or a test, that has no
// auth store keeps working unchanged.
func (s *Server) UseAuth(a *auth.Store) { s.auth = a }

// GatewayStatus is the part of the gateway the socket reports on.
type GatewayStatus interface {
	Status() gateway.Status
}

// UseGateway enables gateway.status. Call it before Serve; a daemon with the
// gateway off doesn't.
func (s *Server) UseGateway(g GatewayStatus) { s.gateway = g }

// UseConfig records the fingerprint of the config the daemon started with,
// for ping to report. Call it before Serve.
func (s *Server) UseConfig(fingerprint string) { s.config = fingerprint }

// Addr reports the socket path.
func (s *Server) Addr() string { return s.path }

// Serve accepts connections until ctx is cancelled or Close is called.
func (s *Server) Serve(ctx context.Context) error {
	go func() {
		<-ctx.Done()
		s.ln.Close()
	}()

	for {
		conn, err := s.ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				s.wg.Wait()
				return nil
			}
			return fmt.Errorf("accept: %w", err)
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handle(ctx, conn)
		}()
	}
}

// Close stops listening and removes the socket file.
func (s *Server) Close() error {
	s.closeOnce.Do(func() { close(s.closing) })
	err := s.ln.Close()
	os.Remove(s.path)
	return err
}

// handle serves one request/response exchange.
func (s *Server) handle(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	// Reading the request is always quick; only running it can be slow.
	_ = conn.SetDeadline(time.Now().Add(RequestTimeout))

	body, err := io.ReadAll(io.LimitReader(conn, 1<<20))
	if err != nil {
		s.lg("err", err).Warnf("outpost: read request: %v", err)
		return
	}
	req, err := decodeRequest(body)
	if err != nil {
		writeResponse(conn, errorResponse(fmt.Errorf("malformed request: %w", err)))
		return
	}
	if req.Command == CmdWatch {
		s.watch(ctx, conn)
		return
	}
	if req.Command == CmdBusTail {
		s.busTail(ctx, conn, req)
		return
	}
	if req.Command == CmdTaskRun {
		s.taskRun(ctx, conn, req)
		return
	}

	// Now that the command is known, give it its own budget. A flat bound
	// cancelled a backup of a large storage directory partway through and
	// reported a failure for work that would have succeeded.
	budget := Timeout(req.Command)
	_ = conn.SetDeadline(time.Now().Add(budget))

	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	start := time.Now()
	resp := s.dispatch(ctx, req)
	writeResponse(conn, resp)
	// The command and service only: a request's other arguments can carry a
	// secret's value or a password.
	line := s.lg("command", req.Command, "ok", resp.OK, "took", time.Since(start).Round(time.Microsecond))
	if req.Service != "" {
		line = line.With("service", req.Service)
	}
	line.Debugf("%s", req.Command)
}

// dispatch maps a request onto the supervisor's public API.
func (s *Server) dispatch(ctx context.Context, req Request) Response {
	switch req.Command {
	case CmdPing:
		return Response{OK: true, Message: "pong", Version: version.Short(), Config: s.config, PID: os.Getpid(), Started: s.started}

	case CmdList:
		services, err := s.sup.List(ctx)
		if err != nil {
			return errorResponse(err)
		}
		return Response{OK: true, Services: services}

	case CmdStatus:
		st, err := s.sup.Status(ctx, req.Service)
		if err != nil {
			return errorResponse(err)
		}
		return Response{OK: true, Status: &st}

	case CmdStart:
		if err := s.sup.StartService(ctx, req.Service); err != nil {
			return errorResponse(err)
		}
		return Response{OK: true, Message: fmt.Sprintf("started %s", req.Service)}

	case CmdStop:
		if err := s.sup.StopService(ctx, req.Service); err != nil {
			return errorResponse(err)
		}
		return Response{OK: true, Message: fmt.Sprintf("stopped %s", req.Service)}

	case CmdRestart:
		if err := s.sup.RestartService(ctx, req.Service); err != nil {
			return errorResponse(err)
		}
		return Response{OK: true, Message: fmt.Sprintf("restarted %s", req.Service)}

	case CmdForget:
		if err := s.sup.Forget(ctx, req.Service); err != nil {
			return errorResponse(err)
		}
		return Response{OK: true, Message: fmt.Sprintf("cleared %s", req.Service)}

	case CmdApply:
		services, err := s.sup.ApplyNow(ctx)
		if err != nil {
			return errorResponse(err)
		}
		return Response{OK: true, Services: services, Message: "applied"}

	case CmdEvents:
		events, err := s.sup.Events(ctx, req.Service, req.Limit)
		if err != nil {
			return errorResponse(err)
		}
		return Response{OK: true, Events: events}

	case CmdBackup:
		// An empty service name backs up everything (§10).
		if req.Service == "" {
			archives, err := s.sup.BackupAll(ctx)
			if err != nil {
				return errorResponse(err)
			}
			return Response{OK: true, Archives: archives, Message: fmt.Sprintf("backed up %d service(s)", len(archives))}
		}
		archive, err := s.sup.Backup(ctx, req.Service)
		if err != nil {
			return errorResponse(err)
		}
		return Response{OK: true, Archives: []backup.Archive{archive}, Message: "backed up " + req.Service}

	case CmdRestore:
		archive, err := s.sup.Restore(ctx, req.Service, req.Timestamp)
		if err != nil {
			return errorResponse(err)
		}
		msg := fmt.Sprintf("restored %s from %s", req.Service, archive.Timestamp)
		if _, err := backup.ReadSidecar(archive.Path); errors.Is(err, backup.ErrNoSidecar) {
			// The restore went ahead, as it must for an archive made before
			// sidecars, but whoever asked should know it wasn't checked.
			msg += " (it was made before Outpost recorded checksums, so it couldn't be checked first)"
		}
		return Response{OK: true, Archives: []backup.Archive{archive}, Message: msg}

	case CmdUserAdd, CmdUserPasswd, CmdUserRemove, CmdUserList, CmdUserGroups,
		CmdUserDisable, CmdUserEnable, CmdUserLogout, CmdUserAdmin, CmdUserSignIns, CmdUserTailnet, CmdAuthRotate,
		CmdUser2FAReset, CmdUser2FARequire, CmdUserInvite, CmdUserResetLink, CmdUserEdit:
		return s.dispatchAuth(ctx, req)

	case CmdTokenCreate, CmdTokenList, CmdTokenRevoke, CmdTokenClients, CmdTokenRevokeClient:
		return s.dispatchToken(ctx, req)

	case CmdSecretList, CmdSecretSet, CmdSecretRemove, CmdSecretBind, CmdSecretUnbind:
		return s.dispatchSecret(ctx, req)

	case CmdAIStatus, CmdAISet, CmdAIReset, CmdAITest, CmdAIRegenerate, CmdAIApps, CmdAIAppsReset, CmdAIKey:
		return s.dispatchAI(ctx, req)

	case CmdMailStatus, CmdMailAccount, CmdMailCheck, CmdMailAliasAdd, CmdMailAliasRemove, CmdMailSend, CmdMailRegenerate:
		return s.dispatchMail(ctx, req)

	case CmdExposureSet, CmdExposureReset, CmdExposureMCP, CmdExposureMCPReset, CmdAccessSet, CmdAccessReset:
		return s.dispatchExposure(ctx, req)

	case CmdBusStreams, CmdBusEvents, CmdBusConsumers, CmdBusDLQList, CmdBusDLQReplay, CmdBusPublish:
		return s.dispatchBus(ctx, req)

	case CmdTaskList, CmdTaskShow, CmdTaskAdd, CmdTaskEnable, CmdTaskRemove, CmdTaskRuns, CmdTaskPast:
		return s.dispatchTask(ctx, req)

	case CmdGatewayStatus:
		if s.gateway == nil {
			return errorResponse(errors.New("the gateway is off; turn it on with [gateway] enabled = true in config.toml, then run `outpost daemon restart`"))
		}
		st := s.gateway.Status()
		return Response{OK: true, Gateway: &st}

	case CmdStats:
		return s.dispatchStats(req)

	case CmdLogs:
		return s.dispatchLogs(ctx, req)

	case CmdPrune:
		if req.Prune == nil {
			return errorResponse(errors.New("backups.prune: no policy given"))
		}
		pruned, err := s.sup.PruneBackups(ctx, req.Service, req.Prune.Policy, req.Prune.DryRun)
		if err != nil {
			// What did go is still worth reporting alongside what didn't.
			resp := errorResponse(err)
			resp.Pruned = pruned
			return resp
		}
		return Response{OK: true, Pruned: pruned}

	case CmdRestoreTo:
		archive, note, err := s.sup.RestoreTo(ctx, req.Service, req.Timestamp, req.Dir)
		if err != nil {
			return errorResponse(err)
		}
		msg := fmt.Sprintf("unpacked %s's backup %s into %s", req.Service, archive.Timestamp, req.Dir)
		if note != "" {
			msg += "; " + note
		}
		return Response{OK: true, Archives: []backup.Archive{archive}, Message: msg}

	case CmdVerify:
		verified, err := s.sup.VerifyBackups(ctx, req.Service)
		if err != nil {
			resp := errorResponse(err)
			resp.Verified = verified
			return resp
		}
		return Response{OK: true, Verified: verified}

	case CmdBackups:
		archives, err := s.sup.ListBackups(ctx, req.Service)
		if err != nil {
			return errorResponse(err)
		}
		return Response{OK: true, Archives: archives}

	default:
		return errorResponse(fmt.Errorf("unknown command %q", req.Command))
	}
}

// dispatchLink makes an invite or reset link. It needs the gateway: the link
// opens one of its pages, and its address comes from the gateway's.
func (s *Server) dispatchLink(ctx context.Context, cmd string, u UserRequest) Response {
	if s.gateway == nil {
		return errorResponse(errors.New("invite and reset links open a page on the gateway, which is off; turn it on with [gateway] enabled = true in config.toml, then run `outpost daemon restart`"))
	}
	st := s.gateway.Status()
	origin := st.PublicURL
	// A link that can't be emailed is still made and printed, with why: by
	// then it exists, and the admin can send it another way.
	send := func(p auth.User, link LinkInfo, reset bool, msg string) string {
		if !u.Send {
			return msg
		}
		what := "invite"
		if reset {
			what = "password reset"
		}
		err := gateway.SendLink(ctx, s.mail, st.Portal, auth.User{}, p, gateway.IssuedLink{URL: link.URL, ExpiresAt: link.ExpiresAt}, reset, time.Now())
		if err != nil {
			return msg + "\ncouldn't email it: " + err.Error()
		}
		s.feed(ctx, gateway.EventPeople, p.Username+"'s "+what+" link emailed to them from the CLI")
		return msg + "\nemailed to " + p.Email
	}
	if cmd == CmdUserResetLink {
		name := strings.ToLower(strings.TrimSpace(u.Username))
		tok, exp, err := s.auth.CreateLink(name, auth.LinkReset, "")
		if err != nil {
			return errorResponse(err)
		}
		s.feed(ctx, gateway.EventPeople, "a password reset link for "+name+" made from the CLI")
		link := LinkInfo{URL: gateway.LinkURL(origin, auth.LinkReset, tok), ExpiresAt: exp}
		msg := "reset link for " + name + "; it works once, and their current password keeps working until they use it"
		if u.Send {
			p, err := s.auth.GetUser(name)
			if err != nil {
				return errorResponse(err)
			}
			msg = send(p, link, true, msg)
		}
		return Response{OK: true, Message: msg, Link: &link}
	}
	p, tok, exp, err := gateway.InvitePerson(s.auth, gateway.Invite{
		Username: u.Username, DisplayName: u.DisplayName, Email: u.Email,
		Admin: u.Admin, Groups: u.AddGroups,
	}, "")
	if err != nil {
		return errorResponse(err)
	}
	s.feed(ctx, gateway.EventPeople, "an invite link for "+p.Username+" made from the CLI")
	msg := "invite link for " + p.Username
	if p.Admin {
		msg += " (admin)"
	}
	link := LinkInfo{URL: gateway.LinkURL(origin, auth.LinkInvite, tok), ExpiresAt: exp}
	return Response{OK: true, Message: send(p, link, false, msg+"; it works once, for them to choose a password"), Link: &link}
}

// errNoAuth is what user management says on a daemon without an auth store,
// instead of a nil-pointer panic.
var errNoAuth = errors.New("user management is not available: this daemon was started without an auth store")

// dispatchAuth serves the user.* and auth.* commands. They go straight to the
// auth store rather than through the supervisor's loop: auth.db is its own
// database with its own locking, and nothing here touches supervisor state.
func (s *Server) dispatchAuth(ctx context.Context, req Request) Response {
	if s.auth == nil {
		return errorResponse(errNoAuth)
	}
	if req.Command == CmdAuthRotate {
		k, err := s.auth.RotateKey()
		if err != nil {
			return errorResponse(err)
		}
		return Response{OK: true, Message: fmt.Sprintf("new signing key %s; the old one stays published for %.0fh",
			k.ID, auth.KeyGracePeriod.Hours())}
	}
	if req.Command == CmdUserList {
		users, err := s.auth.ListUsers()
		if err != nil {
			return errorResponse(err)
		}
		everyone := s.gateway != nil && s.gateway.Status().Require2FA
		infos := make([]UserInfo, 0, len(users))
		for _, u := range users {
			infos = append(infos, userInfo(u, everyone))
		}
		return Response{OK: true, Users: infos}
	}

	if req.User == nil || req.User.Username == "" {
		return errorResponse(fmt.Errorf("%s: a username is required", req.Command))
	}
	u := *req.User
	switch req.Command {
	case CmdUserAdd:
		err := s.auth.AddUser(auth.User{
			Username: u.Username, DisplayName: u.DisplayName, Email: u.Email,
			Admin: u.Admin, Groups: u.AddGroups,
		}, u.Password)
		if err != nil {
			return errorResponse(err)
		}
		msg := "added user " + u.Username
		if u.Admin {
			msg += " (admin)"
		}
		if u.Password == "" {
			msg += "; they can't log in until `outpost user passwd " + u.Username + "` sets a password"
		}
		return Response{OK: true, Message: msg}

	case CmdUserInvite, CmdUserResetLink:
		return s.dispatchLink(ctx, req.Command, u)

	case CmdUserEdit:
		if u.SetDisplayName == nil && u.SetEmail == nil {
			return errorResponse(errors.New("user edit: give --display-name, --email or both"))
		}
		p, err := gateway.EditPerson(s.auth, u.Username, u.SetDisplayName, u.SetEmail)
		if err != nil {
			return errorResponse(err)
		}
		s.feed(ctx, gateway.EventPeople, fmt.Sprintf("%s's details changed from the CLI", p.Username))
		return Response{OK: true, Message: fmt.Sprintf("%s: name %q, email %q", p.Username, p.DisplayName, p.Email)}

	case CmdUserPasswd:
		tokens := s.liveTokens(u.Username)
		if err := s.auth.SetPassword(u.Username, u.Password); err != nil {
			return errorResponse(err)
		}
		s.tokensRevoked(ctx, tokens, u.Username, "password set")
		return Response{OK: true, Message: "set the password for " + u.Username + "; their existing sessions have ended and any access tokens are revoked"}

	case CmdUserRemove:
		tokens := s.liveTokens(u.Username)
		if err := s.auth.RemoveUser(u.Username); err != nil {
			return errorResponse(err)
		}
		s.tokensRevoked(ctx, tokens, u.Username, "user removed")
		return Response{OK: true, Message: "removed user " + u.Username}

	case CmdUserGroups:
		groups, err := s.auth.UpdateGroups(u.Username, u.AddGroups, u.RemoveGroups)
		if err != nil {
			return errorResponse(err)
		}
		list := "no groups"
		if len(groups) > 0 {
			list = strings.Join(groups, ", ")
		}
		return Response{OK: true, Message: u.Username + ": " + list}

	case CmdUserDisable, CmdUserEnable:
		disable := req.Command == CmdUserDisable
		tokens := 0
		if disable {
			tokens = s.liveTokens(u.Username)
		}
		if err := s.auth.SetDisabled(u.Username, disable); err != nil {
			return errorResponse(err)
		}
		if disable {
			s.tokensRevoked(ctx, tokens, u.Username, "user disabled")
			return Response{OK: true, Message: "disabled " + u.Username + ", ended their sessions and revoked any access tokens"}
		}
		return Response{OK: true, Message: "enabled " + u.Username}

	case CmdUserAdmin:
		if err := s.auth.SetAdmin(u.Username, u.Admin); err != nil {
			return errorResponse(err)
		}
		if u.Admin {
			return Response{OK: true, Message: u.Username + " is now an admin"}
		}
		return Response{OK: true, Message: u.Username + " is no longer an admin"}

	case CmdUserTailnet:
		if err := s.auth.SetTailnetLogin(u.Username, u.TailnetLogin); err != nil {
			return errorResponse(err)
		}
		if u.TailnetLogin == "" {
			return Response{OK: true, Message: u.Username + " has no tailnet login linked; a login equal to their email still counts as them"}
		}
		return Response{OK: true, Message: "linked tailnet login " + auth.NormalizeTailnetLogin(u.TailnetLogin) + " to " + u.Username}

	case CmdUserSignIns:
		list, err := s.auth.SignIns(u.Username)
		if err != nil {
			return errorResponse(err)
		}
		infos := make([]SignInInfo, 0, len(list))
		for _, si := range list {
			infos = append(infos, SignInInfo{UserAgent: si.UserAgent, IP: si.IP, CreatedAt: si.CreatedAt, LastSeen: si.LastSeen, Apps: si.Apps})
		}
		return Response{OK: true, SignIns: infos}

	case CmdUser2FAReset:
		keys, sessions, tokens, err := s.auth.ResetSecondFactor(u.Username)
		if err != nil {
			return errorResponse(err)
		}
		s.feed(ctx, gateway.EventTwoFactor, fmt.Sprintf("security keys for %s reset by an admin: %d key(s) and the recovery codes removed, %d sign-in(s) ended",
			u.Username, keys, sessions))
		s.tokensRevoked(ctx, tokens, u.Username, "security keys reset")
		return Response{OK: true, Message: fmt.Sprintf("removed %d security key(s) and the recovery codes for %s, ended %d sign-in(s) and revoked %d access token(s); "+
			"they sign in with their password next, and add a key again from their account page", keys, u.Username, sessions, tokens)}

	case CmdUser2FARequire:
		if err := s.auth.SetRequire2FA(u.Username, u.Require2FA); err != nil {
			return errorResponse(err)
		}
		if u.Require2FA {
			s.feed(ctx, gateway.EventTwoFactor, "a security key is now required of "+u.Username)
			return Response{OK: true, Message: u.Username + " now needs a security key; until they add one, signing in reaches only their account page"}
		}
		s.feed(ctx, gateway.EventTwoFactor, "a security key is no longer required of "+u.Username)
		msg := u.Username + " no longer needs a security key; any they have still ask to be used"
		if s.gateway != nil && s.gateway.Status().Require2FA {
			msg += ". [gateway] require_2fa still requires one of everyone"
		}
		return Response{OK: true, Message: msg}

	case CmdUserLogout:
		n, tokens, err := s.auth.RevokeUserAccess(u.Username)
		if err != nil {
			return errorResponse(err)
		}
		s.tokensRevoked(ctx, tokens, u.Username, "user logged out")
		return Response{OK: true, Message: fmt.Sprintf("ended %d session(s) and revoked %d access token(s) for %s", n, tokens, u.Username)}
	}
	return errorResponse(fmt.Errorf("unknown command %q", req.Command))
}

func writeResponse(w io.Writer, resp Response) {
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		return
	}
}
