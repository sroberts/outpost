package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/version"
)

// People over HTTP, for an admin's scripts, and over MCP, for an admin's
// assistant.
//
// The HTTP API is the CLI's equal and hands back links. The MCP server
// doesn't, and changes no email: an assistant reads text it didn't choose,
// from other servers in the same conversation, and a link or a reset
// address it could be talked into handing out is someone's account. So over
// MCP someone can be added and renamed, and the link that lets them in is
// made by a person, on the People page or with the CLI.
const (
	peopleAPIPath = "/.outpost/api/people"
	peopleMCPPath = "/.outpost/mcp/people"
	// peopleMaxBody bounds a request: a few short strings.
	peopleMaxBody = 64 << 10
)

func isPeopleAPIPath(p string) bool {
	return p == peopleAPIPath || strings.HasPrefix(p, peopleAPIPath+"/") || p == peopleMCPPath
}

// personJSON is someone as the API and MCP give them. It has nothing
// secret in it: no hash, no link.
type personJSON struct {
	Username        string     `json:"username"`
	DisplayName     string     `json:"display_name,omitempty"`
	Email           string     `json:"email,omitempty"`
	Admin           bool       `json:"admin"`
	Groups          []string   `json:"groups"`
	Status          string     `json:"status"`
	InviteExpiresAt *time.Time `json:"invite_expires_at,omitempty"`
	LastLoginAt     *time.Time `json:"last_login_at,omitempty"`
	SecurityKeys    int        `json:"security_keys"`
}

func toPersonJSON(u auth.User, now time.Time) personJSON {
	p := personJSON{
		Username: u.Username, DisplayName: u.DisplayName, Email: u.Email,
		Admin: u.Admin, Groups: u.Groups, Status: PersonStatus(u, now),
		SecurityKeys: u.SecurityKeys,
	}
	if p.Groups == nil {
		p.Groups = []string{}
	}
	if !u.InviteExpiresAt.IsZero() {
		t := u.InviteExpiresAt
		p.InviteExpiresAt = &t
	}
	if !u.LastLoginAt.IsZero() {
		t := u.LastLoginAt
		p.LastLoginAt = &t
	}
	return p
}

func (g *Gateway) peopleJSON() ([]personJSON, error) {
	users, err := g.auth.ListUsers()
	if err != nil {
		return nil, err
	}
	now := g.now()
	out := make([]personJSON, 0, len(users))
	for _, u := range users {
		out = append(out, toPersonJSON(u, now))
	}
	return out, nil
}

// servePeopleAPI answers /.outpost/api/people and its MCP server.
//
//	GET  /.outpost/api/people         {"people": [...]}
//	POST /.outpost/api/people/invite  Invite → {"person": ..., "link": {...}}
//	POST /.outpost/api/people/reset   {"username"} → {"link": {...}}
//	POST /.outpost/api/people/edit    {"username", "display_name"?, "email"?} → {"person": ...}
//
// GET takes an admin's session or token; POST only an admin's token, as the
// bus API's does, so no form on another site can post to it with a cookie.
// Either way the token has to be one for every app.
func (g *Gateway) servePeopleAPI(rw http.ResponseWriter, r *http.Request) {
	w := &jsonErrors{ResponseWriter: rw}
	apiHeaders(w.Header())
	if r.URL.Path == peopleMCPPath {
		g.serveRPC(w, r, "Outpost's people MCP server", true, g.peopleMCPCall)
		return
	}
	get := r.Method == http.MethodGet || r.Method == http.MethodHead
	a, ok := g.logsCaller(w, r, "the people API", get)
	if !ok {
		return
	}
	if a.scope != nil {
		http.Error(w, "an access token for every app is needed for the people API", http.StatusForbidden)
		return
	}
	a.passed()

	if r.URL.Path == peopleAPIPath {
		if !get {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		people, err := g.peopleJSON()
		if err != nil {
			g.lg("err", err).Errorf("gateway: people api: %v", err)
			http.Error(w, "couldn't list people", http.StatusInternalServerError)
			return
		}
		writeBusJSON(w, http.StatusOK, map[string]any{"people": people})
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct{ Invite }
	raw := map[string]json.RawMessage{}
	r.Body = http.MaxBytesReader(w, r.Body, peopleMaxBody)
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		http.Error(w, "the body must be a JSON object", http.StatusBadRequest)
		return
	}
	if err := decodeKnown(raw, &body.Invite); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	by, via := a.user.Username, "via the API"

	switch strings.TrimPrefix(r.URL.Path, peopleAPIPath+"/") {
	case "invite":
		u, link, err := g.invitePerson(body.Invite, by, via)
		if err != nil {
			peopleAPIError(w, err)
			return
		}
		writeBusJSON(w, http.StatusOK, map[string]any{"person": toPersonJSON(u, g.now()), "link": link})
	case "reset":
		if body.hasProfile() {
			http.Error(w, "reset takes a username alone", http.StatusBadRequest)
			return
		}
		link, err := g.resetLink(body.Username, by, via)
		if err != nil {
			peopleAPIError(w, err)
			return
		}
		writeBusJSON(w, http.StatusOK, map[string]any{"link": link})
	case "edit":
		if body.Admin || len(body.Groups) > 0 {
			http.Error(w, "edit changes display_name and email only", http.StatusBadRequest)
			return
		}
		// Only what the body names changes: absent leaves a field alone, ""
		// clears it.
		var name, email *string
		if _, ok := raw["display_name"]; ok {
			name = &body.DisplayName
		}
		if _, ok := raw["email"]; ok {
			email = &body.Email
		}
		if name == nil && email == nil {
			http.Error(w, "edit needs display_name, email or both", http.StatusBadRequest)
			return
		}
		u, err := g.editPerson(body.Username, name, email, by, via)
		if err != nil {
			peopleAPIError(w, err)
			return
		}
		writeBusJSON(w, http.StatusOK, map[string]any{"person": toPersonJSON(u, g.now())})
	default:
		http.Error(w, "not found", http.StatusNotFound)
	}
}

// decodeKnown fills v from an object already read, refusing fields v
// doesn't have, so a misspelt one is an error rather than quietly ignored.
func decodeKnown(raw map[string]json.RawMessage, v any) error {
	b, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("bad body: %v", err)
	}
	return nil
}

func peopleAPIError(w http.ResponseWriter, err error) {
	if errors.Is(err, auth.ErrNoSuchUser) {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	// Everything else the store refuses is about what was asked for, and
	// its message says what to change.
	http.Error(w, err.Error(), http.StatusBadRequest)
}

var peopleMutating = map[string]any{"readOnlyHint": false, "destructiveHint": false, "openWorldHint": false}

func peopleMCPTools() []map[string]any {
	username := map[string]any{"type": "string", "description": "Their username, from list_people."}
	return []map[string]any{
		{
			"name":        "list_people",
			"title":       "List people",
			"description": "Lists everyone who can sign in to Outpost: username, name, email, whether they're an admin, their groups, and their status (active, invited, invite expired, not set up, or turned off).",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			"annotations": readOnly,
		},
		{
			"name":  "add_person",
			"title": "Add a person",
			"description": "Adds someone who can't sign in yet. An admin then sends them an invite link from the People page, where they choose their own password. " +
				"Admins can't be added here, and neither can an email address; set those from the People page or the CLI.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"display_name"},
				"properties": map[string]any{
					"display_name": map[string]any{"type": "string", "description": "Their name, as Outpost greets them."},
					"username":     map[string]any{"type": "string", "description": "What they sign in with. Leave it out to make one from the name: Alex Smith becomes alex.smith."},
					"groups":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Groups to put them in, such as family. An app whose allow setting names a group opens for everyone in it."},
				},
			},
			"annotations": peopleMutating,
		},
		{
			"name":        "rename_person",
			"title":       "Rename a person",
			"description": "Changes the name Outpost shows for someone. Their username stays the same.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"username", "display_name"},
				"properties": map[string]any{
					"username":     username,
					"display_name": map[string]any{"type": "string", "description": "Their new name."},
				},
			},
			"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false},
		},
	}
}

func (g *Gateway) peopleMCPCall(ctx context.Context, a logsAccess, req rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &p); err != nil {
				return nil, &rpcError{rpcInvalidParams, "invalid params"}
			}
		}
		v := ownMCPProtocol
		if ownMCPProtocols[p.ProtocolVersion] {
			v = p.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "outpost-people", "version": version.Get().Version},
			"instructions": "The people who can sign in to this Outpost. list_people says who they are and where each stands; add_person adds someone, and rename_person changes a name. " +
				"Invite and reset links, admin rights and email addresses aren't available here: they let someone into an account, so a person handles them on the People page (" +
				g.portalOrigin + peoplePath + ") or with the outpost CLI. After add_person, tell the user to send the invite from there.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": peopleMCPTools()}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{rpcInvalidParams, "invalid params"}
		}
		args := p.Arguments
		if len(args) == 0 || string(args) == "null" {
			args = json.RawMessage("{}")
		}
		switch p.Name {
		case "list_people":
			return g.toolListPeople(), nil
		case "add_person":
			return g.toolAddPerson(a, args)
		case "rename_person":
			return g.toolRenamePerson(a, args)
		}
		return nil, &rpcError{rpcInvalidParams, "unknown tool: " + p.Name}
	}
	return nil, &rpcError{rpcMethodNotFound, "method not found: " + req.Method}
}

// strictArgs decodes a tool's arguments, refusing any it doesn't take: a
// model that sends admin or email expecting them to work should hear no.
func strictArgs(args json.RawMessage, v any) *rpcError {
	dec := json.NewDecoder(strings.NewReader(string(args)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return &rpcError{rpcInvalidParams, "invalid arguments: " + err.Error()}
	}
	return nil
}

func (g *Gateway) toolListPeople() map[string]any {
	people, err := g.peopleJSON()
	if err != nil {
		g.lg("err", err).Errorf("gateway: mcp: list people: %v", err)
		return toolResult("Couldn't list the people.", nil, true)
	}
	var b strings.Builder
	for _, p := range people {
		name := p.DisplayName
		if name == "" {
			name = p.Username
		}
		fmt.Fprintf(&b, "%s (%s): %s", name, p.Username, p.Status)
		if p.Admin {
			b.WriteString(", admin")
		}
		if len(p.Groups) > 0 {
			b.WriteString(", groups " + strings.Join(p.Groups, ", "))
		}
		b.WriteString("\n")
	}
	return toolResult(strings.TrimSuffix(b.String(), "\n"), map[string]any{"people": people}, false)
}

func (g *Gateway) toolAddPerson(a logsAccess, args json.RawMessage) (any, *rpcError) {
	// No email: a tailnet login matches a user with no link of their own by
	// email (UserForTailnetLogin), so an email chosen here would let that
	// login through a tailnet node's tcp forwards with no invite at all.
	var in struct {
		DisplayName string   `json:"display_name"`
		Username    string   `json:"username"`
		Groups      []string `json:"groups"`
	}
	if e := strictArgs(args, &in); e != nil {
		return nil, e
	}
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	if in.DisplayName == "" {
		return toolResult("display_name is required.", nil, true), nil
	}
	username := strings.ToLower(strings.TrimSpace(in.Username))
	if username == "" {
		username = suggestUsername(in.DisplayName)
		if username == "" {
			return toolResult("Couldn't make a username from that name; give one.", nil, true), nil
		}
	}
	if _, err := g.auth.GetUser(username); err == nil {
		return toolResult(username+" is already here; choose another username.", nil, true), nil
	}
	err := g.auth.AddUser(auth.User{Username: username, DisplayName: in.DisplayName, Groups: in.Groups}, "")
	if err != nil {
		return toolResult(err.Error(), nil, true), nil
	}
	g.activity.record(EventPeople, "%s added %s via MCP", a.user.Username, username)
	u, err := g.auth.GetUser(username)
	if err != nil {
		return toolResult(err.Error(), nil, true), nil
	}
	return toolResult(fmt.Sprintf("Added %s as %s. They can't sign in until they're sent an invite: open %s and choose Send invite beside them.",
		displayName(u), username, g.portalOrigin+peoplePath), map[string]any{"person": toPersonJSON(u, g.now())}, false), nil
}

func (g *Gateway) toolRenamePerson(a logsAccess, args json.RawMessage) (any, *rpcError) {
	var in struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
	}
	if e := strictArgs(args, &in); e != nil {
		return nil, e
	}
	if strings.TrimSpace(in.DisplayName) == "" {
		return toolResult("display_name is required.", nil, true), nil
	}
	u, err := g.editPerson(strings.ToLower(strings.TrimSpace(in.Username)), &in.DisplayName, nil, a.user.Username, "via MCP")
	if err != nil {
		return toolResult(err.Error(), nil, true), nil
	}
	return toolResult("Renamed "+u.Username+" to "+displayName(u)+".", map[string]any{"person": toPersonJSON(u, g.now())}, false), nil
}
