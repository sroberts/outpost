package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/sroberts/outpost/internal/auth"
)

const (
	peoplePath   = "/people"
	peopleJSPath = "/.outpost/static/people.js"
)

var peopleURL = versioned(peopleJSPath, "static/people.js")

// peopleView is the People page.
type peopleView struct {
	Rows   []personRow
	Issued *issuedView // the link just made, shown this once
	Error  string      // about the invite form
	// UserError says Error is about the username, so it's shown at that
	// field rather than at the top of the form.
	UserError bool
	Notice    string
	// NoticeFor is the person Notice is about: it's shown in their row,
	// where an edit lands, rather than at the top of a long page.
	NoticeFor string
	// Form is what was typed into the invite form, kept on a failure.
	Form inviteForm
	// RowError is an error from a form on the row for ErrorFor.
	ErrorFor, RowError string
	// MailReady says Outpost can email a link, so the forms offer to.
	MailReady bool
	// InviteApps are the apps not open to everyone, which the invite form
	// can let the new person open.
	InviteApps []inviteApp
	// KnownGroups are the groups people are in, offered as they type one,
	// since a mistyped group is a new one that opens nothing.
	KnownGroups []string
}

// inviteApp is an app the invite form offers.
type inviteApp struct {
	Name, Title string
	Checked     bool
}

type inviteForm struct {
	DisplayName, Username, Email, Groups string
	Admin                                bool
	// Apps are the apps ticked for them to open.
	Apps []string
	// Send is "email the invite to them", which starts ticked.
	Send bool
}

// blank says nothing was typed or ticked: a fresh form, not one sent back
// with an error.
func (f inviteForm) blank() bool {
	return f.DisplayName == "" && f.Username == "" && f.Email == "" && f.Groups == "" && !f.Admin && !f.Send && len(f.Apps) == 0
}

type personRow struct {
	Username string
	Name     string
	// DisplayName is the name as stored, for the edit form: Name falls back
	// on the username, so it can't tell an empty name from one that matches.
	DisplayName string
	Email       string
	// EmailSelf is an email they set themselves, which matches no tailnet
	// login until an admin saves it.
	EmailSelf bool
	Status    string // PersonStatus's words
	Invite    string // when an invite stops working, for someone invited
	Admin     bool
	Groups    string
	LastSeen  string
	HasKey    bool // a reset still leaves them needing their security key
	// CanInvite and CanReset say which link they can be sent.
	CanInvite, CanReset bool
	// Self is the admin looking at the page, who changes their own
	// password on their account page rather than by link.
	Self   bool
	Error  string // from a form on this row
	Notice string // a confirmation of an edit to this row
}

// issuedView is a link just made, with a message to send it in.
type issuedView struct {
	Username string
	Name     string
	Reset    bool
	URL      string
	Expires  string
	Message  string
	// Apps are the apps they were let open; AccessError what went wrong
	// letting them open the rest.
	Apps        string
	AccessError string
	// AlsoOpen says some apps are open to everyone, so Apps isn't all.
	AlsoOpen bool
	// Emailed is the address the link was emailed to; MailError why it
	// couldn't be, when the admin asked for it to be.
	Emailed   string
	MailError string
	// Held is the URL that shows this again for a few minutes, or "".
	Held string
	// Done is where the panel's Done goes: back to the person's page when
	// the link was made there, or "" for the People list.
	Done string
}

func (g *Gateway) peopleUser(w http.ResponseWriter, r *http.Request) (auth.User, bool) {
	return g.adminUser(w, r, peoplePath, "Only an admin can manage people.")
}

func (g *Gateway) peoplePage(w http.ResponseWriter, r *http.Request) {
	u, ok := g.peopleUser(w, r)
	if !ok {
		return
	}
	v := peopleView{}
	v.NoticeFor, v.Notice = g.peopleNotice(r)
	if handle := r.URL.Query().Get("issued"); handle != "" {
		if v.Issued = g.heldIssuedFor(r, u, handle); v.Issued == nil {
			v.NoticeFor, v.Notice = "", "That link isn't shown here any more. If it wasn't sent, make a new one from their row."
		}
	}
	g.renderPeople(w, r, u, http.StatusOK, v)
}

// peopleNotice reads the confirmation an edit redirects with. Only a fixed
// verb and a username come from the URL, and the name shown is the store's.
func (g *Gateway) peopleNotice(r *http.Request) (username, notice string) {
	q := r.URL.Query()
	if q.Get("done") == "removed" {
		// Said only of a username that could be someone's and is nobody's
		// now, so a crafted link can't announce a removal that didn't happen
		// to someone who's still here.
		name := q.Get("user")
		if auth.ValidUsername(name) != nil {
			return "", ""
		}
		if _, err := g.auth.GetUser(name); !errors.Is(err, auth.ErrNoSuchUser) {
			return "", ""
		}
		return "", "Removed " + name + ". Their sign-ins, access tokens and keys went with them."
	}
	if q.Get("done") != "edited" {
		return "", ""
	}
	p, err := g.auth.GetUser(q.Get("user"))
	if err != nil {
		return "", ""
	}
	if p.DisplayName == "" {
		return p.Username, "Saved " + p.Username + "'s details. With no name, they're shown by their username."
	}
	return p.Username, "Saved " + displayName(p) + "'s details."
}

func (g *Gateway) renderPeople(w http.ResponseWriter, r *http.Request, u auth.User, status int, v peopleView) {
	users, err := g.auth.ListUsers()
	if err != nil {
		g.lg("err", err).Errorf("gateway: list people: %v", err)
		g.message(w, r, http.StatusInternalServerError, "Something went wrong",
			"Outpost couldn't read the list of people. Try again.", g.portalLink(), "Back to apps")
		return
	}
	now := g.now()
	v.KnownGroups = knownGroups(users)
	v.MailReady = MailReady(g.mail)
	if v.Form.blank() {
		v.Form.Send = true
	}
	if _, ok := g.exposure.(AllowExposure); ok {
		for _, rt := range g.routes.all() {
			if len(rt.Allow) == 0 {
				continue
			}
			v.InviteApps = append(v.InviteApps, inviteApp{Name: rt.Name, Title: firstNonEmpty(rt.Title, titleCase(rt.Name)),
				Checked: slices.Contains(v.Form.Apps, rt.Name)})
		}
		slices.SortFunc(v.InviteApps, func(a, b inviteApp) int { return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)) })
		// Two apps of one title would be two boxes nobody can tell apart,
		// and ticking the wrong one lets them into the wrong app.
		seen := map[string]int{}
		for _, a := range v.InviteApps {
			seen[strings.ToLower(a.Title)]++
		}
		for i, a := range v.InviteApps {
			if seen[strings.ToLower(a.Title)] > 1 {
				v.InviteApps[i].Title = a.Title + " (" + a.Name + ")"
			}
		}
	}
	for _, p := range users {
		row := personRow{
			Username: p.Username, Name: displayName(p), DisplayName: p.DisplayName, Email: p.Email, EmailSelf: p.EmailSelfSet,
			Status: PersonStatus(p, now), Admin: p.Admin,
			Groups:    strings.Join(p.Groups, ", "),
			HasKey:    p.SecurityKeys > 0,
			CanInvite: !p.HasPassword && !p.Disabled,
			CanReset:  p.HasPassword && !p.Disabled && p.Username != u.Username,
			Self:      p.Username == u.Username,
		}
		if row.Status == "invited" {
			row.Invite = expiresWords(now, p.InviteExpiresAt)
		}
		if p.Username == v.ErrorFor {
			row.Error = v.RowError
		}
		if p.Username == v.NoticeFor {
			row.Notice = v.Notice
		}
		if !p.LastLoginAt.IsZero() {
			row.LastSeen = signedInAt(now, p.LastLoginAt)
		}
		v.Rows = append(v.Rows, row)
	}
	g.render(w, r, status, "people", pageData{
		Title:    "People",
		Who:      displayName(u),
		Admin:    u.Admin,
		People:   &v,
		PeopleJS: peopleURL,
	})
}

func (g *Gateway) peopleSubmit(w http.ResponseWriter, r *http.Request) {
	if !g.sameOrigin(r) {
		g.crossOrigin(w, r)
		return
	}
	u, ok := g.peopleUser(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		g.message(w, r, http.StatusBadRequest, "That didn't go through", "The form couldn't be read. Try again.", peoplePath, "Back to people")
		return
	}
	f := r.PostForm
	via := "from " + g.clientIP(r)
	target := strings.TrimSpace(f.Get("username"))
	rowFail := func(err error) { g.rowError(w, r, u, target, err) }

	switch f.Get("action") {
	case "invite":
		form := inviteForm{
			DisplayName: strings.TrimSpace(f.Get("display_name")),
			Username:    strings.TrimSpace(f.Get("username")),
			Email:       strings.TrimSpace(f.Get("email")),
			Groups:      f.Get("groups"),
			Admin:       f.Get("admin") != "",
			Apps:        f["app"],
			Send:        f.Get("send") != "",
		}
		in := Invite{
			Username: form.Username, DisplayName: form.DisplayName, Email: form.Email,
			Admin: form.Admin, Groups: groupList(form.Groups),
		}
		if in.Username == "" {
			in.Username = suggestUsername(form.DisplayName)
		}
		if in.Username == "" {
			g.renderPeople(w, r, u, http.StatusBadRequest, peopleView{Form: form, Error: "Give them a username, or a name to make one from."})
			return
		}
		if auth.ValidUsername(strings.ToLower(in.Username)) != nil {
			g.renderPeople(w, r, u, http.StatusBadRequest, peopleView{Form: form, UserError: true,
				Error: "A username is up to 32 letters, numbers, dots, dashes and underscores, starting with a letter or number. Capitals become lowercase."})
			return
		}
		// A form always describes a new person: inviting someone who exists
		// again is the button on their row.
		if _, err := g.auth.GetUser(strings.ToLower(in.Username)); err == nil {
			g.renderPeople(w, r, u, http.StatusBadRequest, peopleView{Form: form, UserError: true,
				Error: "Someone called " + strings.ToLower(in.Username) + " is already here. Choose another username; their own row below has their links."})
			return
		}
		p, link, err := g.invitePerson(in, u.Username, via)
		if err != nil {
			g.renderPeople(w, r, u, http.StatusBadRequest, peopleView{Form: form, Error: err.Error()})
			return
		}
		iv := g.mailIssued(r, u, p, link, false, form.Send && p.Email != "", via)
		if !p.Admin {
			iv.Apps, iv.AccessError = g.letOpen(r, u, p, form.Apps, via)
			iv.AlsoOpen = slices.ContainsFunc(g.routes.all(), func(rt route) bool { return len(rt.Allow) == 0 && !rt.Hidden })
		}
		g.showIssued(w, r, u, iv)
	case "resend":
		p, link, err := g.invitePerson(Invite{Username: target}, u.Username, via)
		if err != nil {
			rowFail(err)
			return
		}
		g.showIssued(w, r, u, g.mailIssued(r, u, p, link, false, f.Get("send") != "", via))
	case "reset":
		link, err := g.resetLink(target, u.Username, via)
		if err != nil {
			rowFail(err)
			return
		}
		p, err := g.auth.GetUser(strings.ToLower(target))
		if err != nil {
			rowFail(err)
			return
		}
		g.showIssued(w, r, u, g.mailIssued(r, u, p, link, true, f.Get("send") != "", via))
	case "edit":
		name, email := f.Get("display_name"), f.Get("email")
		p, err := g.editPerson(target, &name, &email, u.Username, via)
		if err != nil {
			rowFail(err)
			return
		}
		http.Redirect(w, r, peoplePath+"?"+url.Values{"done": {"edited"}, "user": {p.Username}}.Encode()+"#p-"+p.Username, http.StatusSeeOther)
	default:
		g.message(w, r, http.StatusBadRequest, "That didn't go through", "Outpost didn't recognise that form.", peoplePath, "Back to people")
	}
}

// rowError shows an error beside the row it came from, or above the list
// for someone who isn't there any more.
func (g *Gateway) rowError(w http.ResponseWriter, r *http.Request, u auth.User, username string, err error) {
	v := peopleView{ErrorFor: strings.ToLower(username), RowError: err.Error()}
	if errors.Is(err, auth.ErrNoSuchUser) {
		v = peopleView{Error: "There's nobody called " + username + " any more."}
	}
	g.renderPeople(w, r, u, http.StatusBadRequest, v)
}

// issued words a link just made, with a message the admin can send as is.
func (g *Gateway) issued(p auth.User, link IssuedLink, reset bool) *issuedView {
	exp := expiresWords(g.now(), link.ExpiresAt)
	name := displayName(p)
	first := name
	if i := strings.IndexByte(first, ' '); i > 0 {
		first = first[:i]
	}
	portal := g.cfg.PortalName()
	var msg string
	if reset {
		msg = "Hi " + first + ", here's a link to choose a new password for " + portal + ": " + link.URL +
			"\nIt " + exp + ". Your username is " + p.Username + "."
	} else {
		msg = "Hi " + first + ", I've set you up on " + portal + ". Open this link to choose a password: " + link.URL +
			"\nIt " + exp + ". Your username is " + p.Username + "."
	}
	return &issuedView{Username: p.Username, Name: name, Reset: reset, URL: link.URL, Expires: exp, Message: msg}
}

// mailIssued is issued, having emailed the link to p first when the admin
// asked. A link that couldn't be sent is still shown, with why, so the
// admin can send it another way: it's already made, and is shown only for
// a few minutes (issuedHoldFor).
func (g *Gateway) mailIssued(r *http.Request, by, p auth.User, link IssuedLink, reset, send bool, via string) *issuedView {
	iv := g.issued(p, link, reset)
	if !send {
		return iv
	}
	what := "invite"
	if reset {
		what = "password reset"
	}
	if err := SendLink(r.Context(), g.mail, g.cfg.PortalName(), by, p, link, reset, g.now()); err != nil {
		g.lg("user", by.Username, "for", p.Username, "err", err).Warnf("gateway: emailing %s's %s link failed: %v", p.Username, what, err)
		iv.MailError = err.Error()
		return iv
	}
	iv.Emailed = p.Email
	g.activity.record(EventPeople, "%s emailed %s's %s link to them %s", by.Username, p.Username, what, via)
	return iv
}

// letOpen adds username to the allow list of each app named, over its
// manifest, and says which it did and what went wrong with the rest. An
// app open to everyone is left as it is: adding a name would shut everyone
// else out.
func (g *Gateway) letOpen(r *http.Request, by, p auth.User, apps []string, via string) (string, string) {
	username := p.Username
	a, ok := g.exposure.(AllowExposure)
	if !ok || len(apps) == 0 {
		return "", ""
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	g.letOpenMu.Lock()
	defer g.letOpenMu.Unlock()
	// The route table is only as fresh as the last refresh, and an allow
	// list read from it is written back whole: a change made since, here or
	// from the CLI, would be undone.
	g.refreshRoutes(ctx)
	var done, failed []string
	wrote := false
	for _, name := range apps {
		rt, ok := g.routes.get(name)
		if !ok || len(rt.Allow) == 0 {
			continue
		}
		title := firstNonEmpty(rt.Title, titleCase(rt.Name))
		// Already let in, by name or by a group given in the same form: a
		// name added as well would outlast their leaving that group.
		if allowed(p, rt) {
			done = append(done, title)
			continue
		}
		if err := a.SetAllow(ctx, rt.Name, append(slices.Clone(rt.Allow), username), by.Username); err != nil {
			g.lg("user", by.Username, "app", rt.Name, "err", err).Warnf("gateway: letting %s open %s: %v", username, rt.Name, err)
			failed = append(failed, title)
			continue
		}
		g.activity.record(EventExposure, "%s let %s open %s %s", by.Username, username, rt.Name, via)
		done = append(done, title)
		wrote = true
	}
	if wrote {
		g.refreshRoutes(r.Context())
	}
	var problem string
	if len(failed) > 0 {
		problem = "Outpost couldn't let them open " + andList(failed) + ". Try again under each app's Manage menu."
	}
	return andList(done), problem
}

// knownGroups are the groups users are in, sorted.
func knownGroups(users []auth.User) []string {
	var out []string
	for _, u := range users {
		for _, gr := range u.Groups {
			if !slices.Contains(out, gr) {
				out = append(out, gr)
			}
		}
	}
	slices.Sort(out)
	return out
}

// groupList reads a comma- or space-separated list of groups.
func groupList(s string) []string {
	var out []string
	for _, g := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		if g = strings.ToLower(strings.TrimSpace(g)); g != "" {
			out = append(out, g)
		}
	}
	return out
}

var notUsername = regexp.MustCompile(`[^a-z0-9._-]+`)

// suggestUsername makes a username from a name, for an admin who only typed
// the name: "Alex Smith" is "alex.smith". It's "" when nothing usable is left,
// as with a name in a script the username rule doesn't cover.
func suggestUsername(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = strings.Join(strings.Fields(s), ".")
	s = notUsername.ReplaceAllString(s, "")
	s = strings.TrimLeft(s, "._-")
	if len(s) > 32 {
		s = strings.TrimRight(s[:32], "._-")
	}
	if auth.ValidUsername(s) != nil {
		return ""
	}
	return s
}
