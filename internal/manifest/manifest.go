package manifest

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// Service represents a single service declaration in the manifest.
type Service struct {
	Name           string            `toml:"name"`
	Runtime        string            `toml:"runtime"`
	Binary         string            `toml:"binary"`
	Args           []string          `toml:"args"`
	Env            map[string]string `toml:"env"`
	Port           int               `toml:"port"`
	Storage        string            `toml:"storage"`
	TailscaleName  string            `toml:"tailscale_name"`
	Visibility     string            `toml:"visibility"` // "tailnet" (default) or "gateway"; see visibility.go
	Funnel         bool              `toml:"funnel"`
	Healthcheck    string            `toml:"healthcheck"`
	MCP            bool              `toml:"mcp"`
	HermesSkill    bool              `toml:"hermes_skill"`
	RestartPolicy  string            `toml:"restart_policy"`
	BackoffSeconds uint              `toml:"backoff_seconds"`
	// StartGraceSeconds is how long after a start the healthcheck may fail
	// without counting against the service, for anything slow to bind its port.
	StartGraceSeconds uint `toml:"start_grace_seconds"`
	// Source and Release say where `outpost add` got the binary: a GitHub
	// owner/repo and the release tag. `outpost update` reads them to know what
	// to fetch. Neither affects what runs, so neither restarts the service.
	Source  string `toml:"source"`
	Release string `toml:"release"`
	// Verified records that the installed release was checked against a
	// checksum it published, so an update can refuse to replace it with one
	// that can't be.
	Verified bool `toml:"verified"`

	// What the gateway's catalog shows and who may reach the app; see
	// catalog.go. All optional.
	Title       string   `toml:"title"`
	Description string   `toml:"description"`
	Subdomain   string   `toml:"subdomain"`
	Hostname    string   `toml:"hostname"`
	Allow       []string `toml:"allow"`
	Hidden      bool     `toml:"hidden"`
	PublicPaths []string `toml:"public_paths"`
	// MCPPath is where the service serves MCP (Streamable HTTP), such as
	// "/mcp". With it set, the gateway also routes https://<portal>/mcp/<name>
	// there, for clients holding an access token.
	MCPPath string `toml:"mcp_path"`
	// MCPFunnel answers MCPPath, and nothing else of the app, from the
	// internet through Funnel, for access tokens made for the internet and
	// this app. See docs/design/mcp-over-funnel.md.
	MCPFunnel bool `toml:"mcp_funnel"`
	// MCPGateway is what the gateway's merged endpoint, /mcp, offers of the
	// app; see mcpgateway.go.
	MCPGateway MCPGateway `toml:"mcp_gateway"`

	// TCP forwards raw TCP from the service's tailnet node to loopback, for
	// protocols the HTTP proxy can't carry, such as SSH: each key is a port on
	// the node, each value the service's port on 127.0.0.1. The gateway can't
	// log a raw stream in, so with it on the node admits only callers whose
	// tailnet login belongs to an Outpost user allowed this app; see tcp.go.
	TCP map[string]int `toml:"tcp"`

	// Bus declares the event bus subjects this service publishes and subscribes
	// to; Outpost mints per-app NATS credentials granting exactly those rights.
	Bus Bus `toml:"bus"`

	// Secrets, Mail and AI are what the operator gives the service from what
	// Outpost holds; see grants.go. Secrets names shared secrets made with
	// `outpost secret set`, by name; their values never go in a manifest.
	Secrets []string  `toml:"secrets"`
	Mail    MailGrant `toml:"mail"`
	AI      AIGrant   `toml:"ai"`

	// unknown is the keys the file had that no field takes, which are
	// otherwise ignored without a word, a misspelt one with them.
	unknown []string

	// root is the Outpost home that a relative storage path resolves against.
	// Unexported so TOML cannot set it: it comes from where the manifest was
	// loaded, never from the manifest's own contents.
	root string
}

// UnknownKeys are the keys in the manifest's file that no field takes. They
// are ignored, so the daemon warns about them: a misspelt `funel = true`
// would otherwise do nothing and say nothing.
func (s *Service) UnknownKeys() []string { return append([]string(nil), s.unknown...) }

// SetRoot records the Outpost home a relative storage path resolves against.
// Load and LoadDir do this themselves; callers that build a Service by hand
// need it so `storage = "data/x"` does not depend on the process's working
// directory.
func (s *Service) SetRoot(root string) {
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	s.root = root
}

// Load reads and parses a TOML file into a Service.
func Load(path string) (*Service, error) {
	var svc Service
	md, err := toml.DecodeFile(path, &svc)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	for _, k := range md.Undecoded() {
		svc.unknown = append(svc.unknown, k.String())
	}
	// Manifests live at <root>/services/<name>.toml, so the root is two levels
	// up. A relative storage path resolves against that rather than against
	// whatever working directory launchd or systemd happened to hand us.
	svc.SetRoot(filepath.Dir(filepath.Dir(path)))
	if svc.Name == "" {
		// Filename minus extension is the service name unless overridden (§5).
		base := filepath.Base(path)
		svc.Name = strings.TrimSuffix(base, filepath.Ext(base))
	}
	svc.setDefault()
	return &svc, nil
}

// LoadDir reads all .toml files in the given directory and returns the parsed
// services along with any validation errors.
func LoadDir(dir string) ([]*Service, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read dir %s: %w", dir, err)
	}

	var services []*Service
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".toml") {
			continue
		}
		svc, err := Load(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		services = append(services, svc)
	}

	return services, nil
}

// validateWith checks a single Service for schema violations.
func (s *Service) validateWith(opts Options) []error {
	var errs []error

	switch s.Name {
	case "":
		errs = append(errs, fmt.Errorf("name is required"))
	case PortalNodeName:
		errs = append(errs, fmt.Errorf("name %q is reserved for the portal's tailnet node; rename the service", s.Name))
	case DaemonLogName:
		errs = append(errs, fmt.Errorf("name %q is reserved: the daemon keeps its own log as logs/%s.log; rename the service", s.Name, s.Name))
	case AccessLogName:
		errs = append(errs, fmt.Errorf("name %q is reserved: the gateway keeps its access log as logs/%s.log; rename the service", s.Name, s.Name))
	case OutpostArchiveName:
		errs = append(errs, fmt.Errorf("name %q is reserved: Outpost keeps backups of its own data as backups/%s; rename the service", s.Name, s.Name))
	}
	if s.Runtime == "" {
		errs = append(errs, fmt.Errorf("runtime is required"))
	} else if s.Runtime != "process" {
		errs = append(errs, fmt.Errorf("runtime must be \"process\", got %q: Outpost supervises native processes only", s.Runtime))
	}
	if s.Port <= 0 {
		errs = append(errs, fmt.Errorf("port is required and must be > 0"))
	}
	if s.Storage == "" {
		errs = append(errs, fmt.Errorf("storage is required"))
	} else if escapesRoot(s.Storage) {
		errs = append(errs, fmt.Errorf("storage %q climbs above the Outpost root; use an absolute path if that is deliberate", s.Storage))
	}
	if opts.RequireDNSName && s.Name != "" && s.Subdomain == "" && s.Hostname == "" && !validLabel(s.Name) {
		errs = append(errs, fmt.Errorf("name %q can't be a DNS label (a-z, 0-9 and '-'), so the gateway has no address for it; rename the service or set subdomain", s.Name))
	}
	if opts.RequireTailscale && s.TailscaleName == "" && !s.GatewayOnly() {
		errs = append(errs, fmt.Errorf("tailscale_name is required (or set tailscale.enabled = false in config.toml)"))
	}

	if s.Binary == "" {
		errs = append(errs, fmt.Errorf("binary is required"))
	}

	// The port is declared once for Outpost and again in whatever way the
	// service takes it. If those disagree, the service runs fine and Outpost
	// health-checks a port nothing is listening on, restarting it forever.
	if argPort, ok := portInArgs(s.Args); ok && s.Port > 0 && argPort != s.Port {
		errs = append(errs, fmt.Errorf("port = %d but args pass --port %d; the healthcheck would probe a port the service is not listening on",
			s.Port, argPort))
	}
	// Same failure through a second door. `outpost add` writes OUTPOST_PORT
	// into every manifest it generates, so editing `port` by hand afterwards
	// and leaving the environment behind is an easy mistake to make.
	if envPort, ok := portInEnv(s.Env); ok && s.Port > 0 && envPort != s.Port {
		errs = append(errs, fmt.Errorf("port = %d but env sets OUTPOST_PORT = %d; the healthcheck would probe a port the service is not listening on "+
			"(pass --port %d to `outpost add`, or drop OUTPOST_PORT and let it be generated)",
			s.Port, envPort, envPort))
	}

	if s.Healthcheck == "" || !strings.HasPrefix(s.Healthcheck, "/") {
		errs = append(errs, fmt.Errorf("healthcheck must start with \"/\""))
	}

	validPolicies := map[string]bool{"on-failure": true, "always": true, "never": true}
	if s.RestartPolicy == "" {
		// default is set in setDefault
	} else if !validPolicies[s.RestartPolicy] {
		errs = append(errs, fmt.Errorf("restart_policy must be one of \"on-failure\", \"always\", \"never\""))
	}

	errs = append(errs, s.validateVisibility()...)
	errs = append(errs, s.validateFunnel(opts)...)
	errs = append(errs, s.validateMCPFunnel(opts)...)
	errs = append(errs, s.validateMCPGateway()...)
	errs = append(errs, s.validateCatalog()...)
	errs = append(errs, s.validateTCP(opts)...)
	errs = append(errs, s.validateBus()...)
	errs = append(errs, s.validateGrants()...)

	return errs
}

// PortalNodeName is reserved for the portal's own tailnet node, whose state
// lives beside the services' nodes, in a directory named after it.
const PortalNodeName = "_portal"

// DaemonLogName is reserved because a service's log is logs/<name>.log, and
// logs/outpost.log is the daemon's own.
const DaemonLogName = "outpost"

// AccessLogName is reserved for the same reason: logs/outpost-access.log is
// the gateway's access log.
const AccessLogName = "outpost-access"

// OutpostArchiveName is reserved because a service's backups are
// backups/<name>/, and backups/_outpost/ holds the daemon's own data: its
// databases, keys, config and manifests (docs/design/backup.md, "Scope").
const OutpostArchiveName = "_outpost"

// Options controls the validation rules that depend on global configuration.
type Options struct {
	// RequireTailscale makes tailscale_name mandatory. False when the
	// installation is not using Tailscale at all (config.toml).
	RequireTailscale bool
	// RequireDNSName makes a service name that can't be a DNS label an
	// error, unless subdomain or hostname gives the app its address. Set when
	// the gateway is on, which serves apps at <name>.<domain>.
	RequireDNSName bool
	// PortalTailscaleName is [gateway] tailscale_name: the portal's own node
	// on the tailnet, which no service may take. "" when it has none.
	PortalTailscaleName string
	// Gateway is whether the gateway is on. Funnel needs it, since without
	// it a node would put the whole app on the internet; Warnings reads it
	// too, as mcp_path only matters to the gateway.
	Gateway bool
	// AppDomain is the gateway's domain for app hosts, for warning about a
	// gateway-only app whose address can't resolve. "" when unknown.
	AppDomain string
}

// DefaultOptions is the strictest set: Tailscale in use.
func DefaultOptions() Options { return Options{RequireTailscale: true} }

// ValidateAll validates a set of services with the default options.
func ValidateAll(services []*Service) []error {
	return ValidateWith(services, DefaultOptions())
}

// ValidateWith validates a set of services for cross-service constraints.
func ValidateWith(services []*Service, opts Options) []error {
	var errs []error

	names := make(map[string]bool)
	ports := make(map[int]bool)
	tsNames := make(map[string]bool)
	hosts := make(map[string]string) // gateway address to the service that has it

	for _, svc := range services {
		// Per-service validation
		for _, err := range svc.validateWith(opts) {
			errs = append(errs, fmt.Errorf("%s: %w", svc.Name, err))
		}

		// Cross-service uniqueness
		if names[svc.Name] {
			errs = append(errs, fmt.Errorf("%s: duplicate name", svc.Name))
		}
		names[svc.Name] = true

		if ports[svc.Port] {
			errs = append(errs, fmt.Errorf("%s: duplicate port %d", svc.Name, svc.Port))
		}
		ports[svc.Port] = true

		// An empty name is not a collision; it is simply unset.
		if svc.TailscaleName != "" {
			if tsNames[svc.TailscaleName] {
				errs = append(errs, fmt.Errorf("%s: duplicate tailscale_name %q", svc.Name, svc.TailscaleName))
			}
			tsNames[svc.TailscaleName] = true
			// The portal's node would be the second to ask for the name, and
			// Tailscale would rename one of them out from under its address.
			if svc.TailscaleName == opts.PortalTailscaleName {
				errs = append(errs, fmt.Errorf("%s: tailscale_name %q is the portal's ([gateway] tailscale_name in config.toml)",
					svc.Name, svc.TailscaleName))
			}
		}

		errs = append(errs, tcpPortClashes(svc, services)...)

		// Two services at one gateway address would leave the second
		// unreachable, with nothing saying why.
		addr := svc.GatewayAddress()
		if other, taken := hosts[addr]; taken {
			errs = append(errs, fmt.Errorf("%s: gateway address %q is already %s's", svc.Name, addr, other))
		} else {
			hosts[addr] = svc.Name
		}
	}

	return errs
}

// PortInEnv reports the port a manifest's environment pins through
// OUTPOST_PORT, so `outpost add` can adopt it rather than allocate a port that
// would then contradict it.
func PortInEnv(env map[string]string) (int, bool) { return portInEnv(env) }

// portInEnv finds the port a service is told through OUTPOST_PORT.
//
// Like portInArgs, it stays quiet about anything it cannot read as a port: a
// value that is not a number is the service's business, not a disagreement.
func portInEnv(env map[string]string) (int, bool) {
	raw, ok := env["OUTPOST_PORT"]
	if !ok {
		return 0, false
	}
	port, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || port <= 0 {
		return 0, false
	}
	return port, true
}

// portInArgs finds a port passed in args as --port N, -port N or --port=N.
//
// A heuristic, deliberately: it only fires on the conventional spellings, and
// says nothing about a service that takes its port some other way.
func portInArgs(args []string) (int, bool) {
	for i, arg := range args {
		name, value, hasValue := strings.Cut(arg, "=")
		if name != "--port" && name != "-port" {
			continue
		}
		if !hasValue {
			if i+1 >= len(args) {
				return 0, false
			}
			value = args[i+1]
		}
		port, err := strconv.Atoi(value)
		if err != nil {
			return 0, false
		}
		return port, true
	}
	return 0, false
}

func (s *Service) setDefault() {
	if s.Runtime == "" {
		s.Runtime = "process"
	}
	if s.Healthcheck == "" {
		s.Healthcheck = "/up"
	}
	if s.RestartPolicy == "" {
		s.RestartPolicy = "on-failure"
	}
	if s.BackoffSeconds == 0 {
		s.BackoffSeconds = 5
	}
	if s.StartGraceSeconds == 0 {
		s.StartGraceSeconds = 30
	}
}

// escapesRoot reports whether a relative storage path climbs out of the Outpost
// root with "..". Absolute and ~-rooted paths are the operator saying plainly
// where they want the data, and are left alone.
func escapesRoot(path string) bool {
	if filepath.IsAbs(path) || strings.HasPrefix(path, "~/") {
		return false
	}
	cleaned := filepath.Clean(path)
	return cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator))
}

// ExpandStorage expands ~ in the storage path and resolves to an absolute path.
// It does not modify the manifest.
//
// A relative path resolves against the Outpost root recorded at load time, so
// the same manifest names the same directory however the daemon was started.
// With no root recorded the path is left relative, which is what a Service
// built by hand outside a manifest directory should get.
func (s *Service) ExpandStorage() string {
	path := s.Storage
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
	}
	if !filepath.IsAbs(path) && s.root != "" {
		path = filepath.Join(s.root, path)
	}
	return filepath.Clean(path)
}

// EnsureStorage creates the service's storage directory with mode 0700 if it is
// absent, and verifies it is a writable directory if it already exists (§5).
func (s *Service) EnsureStorage() error {
	path := s.ExpandStorage()

	fi, err := os.Stat(path)
	switch {
	case err == nil:
		if !fi.IsDir() {
			return fmt.Errorf("storage path %s exists and is not a directory", path)
		}
	case os.IsNotExist(err):
		if err := os.MkdirAll(path, 0o700); err != nil {
			return fmt.Errorf("create storage %s: %w", path, err)
		}
		// MkdirAll honours umask, so set the mode explicitly.
		if err := os.Chmod(path, 0o700); err != nil {
			return fmt.Errorf("chmod storage %s: %w", path, err)
		}
		return nil
	default:
		return fmt.Errorf("stat storage %s: %w", path, err)
	}

	// Probe writability rather than inspecting mode bits: the directory may sit
	// on a read-only mount, or be owned by another user.
	probe, err := os.CreateTemp(path, ".outpost-write-probe-*")
	if err != nil {
		return fmt.Errorf("storage path %s is not writable: %w", path, err)
	}
	probe.Close()
	os.Remove(probe.Name())
	return nil
}
