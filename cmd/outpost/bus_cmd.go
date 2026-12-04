package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/sroberts/outpost/internal/applog"
	"github.com/sroberts/outpost/internal/bus"
)

// esc is how anything an app chose is printed: an event's subject, ids,
// user and payload are an app's to write, down to raw escape sequences, and
// printed as they are they could retitle the reader's terminal, set their
// clipboard or rewrite the lines above, as a log line could (see applog).
var esc = applog.Escape

const busUsage = `usage:
  outpost bus                         list streams and bus status
  outpost bus streams                 list streams and bus status
  outpost bus events [subject]        browse and search events (--stream S, --user U, --type T,
                                      --contains Q, --since D, --limit N)
  outpost bus tail [subject]          tail live events (default outpost.>)
  outpost bus consumers [stream]      inspect consumers and lag (default OUTPOST)
  outpost bus dlq list                view dead letters (--app A, --limit N)
  outpost bus dlq replay <id>         replay a dead letter by ID, event ID, or sequence
  outpost bus publish <subject>       publish a test CloudEvent (--user U, --type T,
                                      --source S, --subject-id ID, --data JSON)`

func (a *app) cmdBus(args []string) error {
	if len(args) == 0 || args[0] == "streams" || args[0] == "status" {
		if len(args) > 1 {
			return errors.New(busUsage)
		}
		return a.cmdBusStreams()
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "events":
		return a.cmdBusEvents(rest)
	case "tail":
		return a.cmdBusTail(rest)
	case "consumers":
		return a.cmdBusConsumers(rest)
	case "dlq":
		return a.cmdBusDLQ(rest)
	case "publish":
		return a.cmdBusPublish(rest)
	case "-h", "--help", "help":
		fmt.Fprintln(a.out, busUsage)
		return nil
	default:
		return fmt.Errorf("unknown bus subcommand %q\n%s", sub, busUsage)
	}
}

func (a *app) cmdBusStreams() error {
	c := a.client()
	if !c.Available() {
		return errNoDaemon()
	}
	ov, err := c.BusStreams()
	if err != nil {
		return err
	}
	state := "stopped"
	if ov.Running {
		state = "running"
	}
	fmt.Fprintf(a.out, "Event bus: %s (%s)\n\n", ov.URL, state)
	if len(ov.Streams) == 0 {
		fmt.Fprintln(a.out, "No streams.")
		return nil
	}
	tw := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "STREAM\tMESSAGES\tBYTES\tCONSUMERS\tRETENTION\tSUBJECTS")
	for _, st := range ov.Streams {
		fmt.Fprintf(tw, "%s\t%d\t%s\t%d\t%s\t%s\n",
			st.Name, st.Messages, formatBytes(st.Bytes), st.Consumers,
			formatRetention(st.MaxAge), strings.Join(st.Subjects, ", "))
	}
	return tw.Flush()
}

func (a *app) cmdBusEvents(args []string) error {
	fs := flag.NewFlagSet("bus events", flag.ContinueOnError)
	fs.SetOutput(a.err)
	stream := fs.String("stream", "", "stream name (default OUTPOST)")
	user := fs.String("user", "", "filter by outpostuser")
	evType := fs.String("type", "", "filter by CloudEvents type")
	contains := fs.String("contains", "", "substring match across event JSON")
	since := fs.String("since", "", "only events after this RFC 3339 time or duration (e.g. 15m)")
	limit := fs.Int("limit", 50, "maximum events to show")
	jsonOut := fs.Bool("json", false, "print raw JSON")

	pos, err := parseOptionalService(fs, "bus events", args)
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return fmt.Errorf("bus events: unexpected argument %q", pos[1])
	}
	q := bus.EventQuery{
		Stream:   strings.TrimSpace(*stream),
		User:     strings.TrimSpace(*user),
		Type:     strings.TrimSpace(*evType),
		Contains: *contains,
		Limit:    *limit,
	}
	if len(pos) == 1 {
		q.Subject = pos[0]
	}
	if s := strings.TrimSpace(*since); s != "" {
		t, err := parseBusSince(s, time.Now())
		if err != nil {
			return err
		}
		q.Since = t
	}

	c := a.client()
	if !c.Available() {
		return errNoDaemon()
	}
	evs, err := c.BusEvents(q)
	var partial *bus.PartialError
	if errors.As(err, &partial) {
		// What was found is still the answer as far as it went.
		defer fmt.Fprintf(a.err, "outpost: %v\n", partial)
	} else if err != nil {
		return err
	}
	if *jsonOut {
		enc := json.NewEncoder(a.out)
		enc.SetIndent("", "  ")
		return enc.Encode(evs)
	}
	if len(evs) == 0 {
		fmt.Fprintln(a.out, "No matching events.")
		return nil
	}
	tw := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SEQ\tTIME\tSUBJECT\tUSER\tID\tDATA")
	for _, r := range evs {
		ts := r.PublishedAt
		if !r.Event.Time.IsZero() {
			ts = r.Event.Time
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\n",
			r.Sequence, ts.Local().Format("2006-01-02 15:04:05"), esc(r.Subject),
			orDash(esc(r.Event.OutpostUser)), orDash(esc(r.Event.ID)), compactPayload(r))
	}
	return tw.Flush()
}

func (a *app) cmdBusTail(args []string) error {
	fs := flag.NewFlagSet("bus tail", flag.ContinueOnError)
	fs.SetOutput(a.err)
	jsonOut := fs.Bool("json", false, "print one JSON record per line")
	pos, err := parseOptionalService(fs, "bus tail", args)
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return fmt.Errorf("bus tail: unexpected argument %q", pos[1])
	}
	subject := "outpost.>"
	if len(pos) == 1 {
		subject = pos[0]
	}

	c := a.client()
	if !c.Available() {
		return errNoDaemon()
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ch, err := c.BusTail(ctx, subject)
	if err != nil {
		return err
	}
	for rec := range ch {
		if *jsonOut {
			b, err := json.Marshal(rec)
			if err != nil {
				return err
			}
			fmt.Fprintln(a.out, string(b))
			continue
		}
		ts := rec.PublishedAt
		if !rec.Event.Time.IsZero() {
			ts = rec.Event.Time
		}
		fmt.Fprintf(a.out, "%s  %s  user=%s  id=%s  %s\n",
			ts.Local().Format("15:04:05"), esc(rec.Subject), orDash(esc(rec.Event.OutpostUser)),
			orDash(esc(rec.Event.ID)), compactPayload(rec))
	}
	return nil
}

func (a *app) cmdBusConsumers(args []string) error {
	fs := flag.NewFlagSet("bus consumers", flag.ContinueOnError)
	fs.SetOutput(a.err)
	pos, err := parseOptionalService(fs, "bus consumers", args)
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return fmt.Errorf("bus consumers: unexpected argument %q", pos[1])
	}
	stream := ""
	if len(pos) == 1 {
		stream = pos[0]
	}

	c := a.client()
	if !c.Available() {
		return errNoDaemon()
	}
	cons, err := c.BusConsumers(stream)
	if err != nil {
		return err
	}
	if len(cons) == 0 {
		fmt.Fprintln(a.out, "No durable consumers.")
		return nil
	}
	tw := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "CONSUMER\tAPP\tFILTER\tDELIVERED\tPENDING\tACK_PENDING\tREDELIVERED\tMAX_DELIVER")
	for _, ci := range cons {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%d\t%d\t%d\n",
			ci.Name, orDash(ci.App), orDash(ci.FilterSubject),
			ci.Delivered, ci.NumPending, ci.NumAckPending, ci.NumRedelivered, ci.MaxDeliver)
	}
	return tw.Flush()
}

func (a *app) cmdBusDLQ(args []string) error {
	if len(args) == 0 || args[0] == "list" {
		rest := args
		if len(rest) > 0 && rest[0] == "list" {
			rest = rest[1:]
		}
		return a.cmdBusDLQList(rest)
	}
	switch args[0] {
	case "replay":
		return a.cmdBusDLQReplay(args[1:])
	default:
		return fmt.Errorf("unknown bus dlq subcommand %q\n%s", args[0], busUsage)
	}
}

func (a *app) cmdBusDLQList(args []string) error {
	fs := flag.NewFlagSet("bus dlq list", flag.ContinueOnError)
	fs.SetOutput(a.err)
	appName := fs.String("app", "", "filter to one app")
	limit := fs.Int("limit", 50, "maximum dead letters to show")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c := a.client()
	if !c.Available() {
		return errNoDaemon()
	}
	entries, err := c.BusDLQList(strings.TrimSpace(*appName), *limit)
	var partial *bus.PartialError
	if errors.As(err, &partial) {
		defer fmt.Fprintf(a.err, "outpost: %v\n", partial)
	} else if err != nil {
		return err
	}
	if len(entries) == 0 {
		fmt.Fprintln(a.out, "No dead letters.")
		return nil
	}
	return writeBusDLQ(a.out, entries)
}

// writeBusDLQ prints dead letters as a table. REASON is what the app said
// when it refused the event; one that ran out of tries has none.
func writeBusDLQ(w io.Writer, entries []bus.DLQEntry) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tAPP\tCONSUMER\tORIGINAL_SUBJECT\tDELIVERIES\tFAILED_AT\tEVENT_ID\tREASON")
	for _, e := range entries {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\t%s\t%s\n",
			esc(e.ID), esc(e.App), orDash(esc(e.Consumer)), orDash(esc(e.OriginalSubject)),
			e.Deliveries, e.FailedAt.Local().Format("2006-01-02 15:04:05"), orDash(esc(e.Event.ID)), orDash(esc(e.Reason)))
	}
	return tw.Flush()
}

func (a *app) cmdBusDLQReplay(args []string) error {
	fs := flag.NewFlagSet("bus dlq replay", flag.ContinueOnError)
	fs.SetOutput(a.err)
	pos, err := parseOptionalService(fs, "bus dlq replay", args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("bus dlq replay: give the dead-letter ID (from `outpost bus dlq list`)")
	}
	c := a.client()
	if !c.Available() {
		return errNoDaemon()
	}
	res, err := c.BusDLQReplay(pos[0])
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "replayed %s (event %s) to %s (seq %d)\n", esc(res.DLQID), orDash(esc(res.EventID)), esc(res.Subject), res.Sequence)
	return nil
}

func (a *app) cmdBusPublish(args []string) error {
	fs := flag.NewFlagSet("bus publish", flag.ContinueOnError)
	fs.SetOutput(a.err)
	user := fs.String("user", "", "outpostuser extension value")
	evType := fs.String("type", "", "CloudEvents type (default <subject>.v1)")
	source := fs.String("source", "", "CloudEvents source (default outpost/<app>)")
	subjectID := fs.String("subject-id", "", "CloudEvents subject (object ID)")
	data := fs.String("data", "{}", "JSON payload")
	pos, err := parseOptionalService(fs, "bus publish", args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("bus publish: subject is required (for example outpost.domestique.workout.moved)")
	}
	if !json.Valid([]byte(*data)) {
		return errors.New("bus publish: --data must be valid JSON")
	}

	c := a.client()
	if !c.Available() {
		return errNoDaemon()
	}
	res, err := c.BusPublish(bus.PublishRequest{
		Subject:   pos[0],
		User:      strings.TrimSpace(*user),
		Type:      strings.TrimSpace(*evType),
		Source:    strings.TrimSpace(*source),
		SubjectID: strings.TrimSpace(*subjectID),
		Data:      json.RawMessage(*data),
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "published %s to %s (stream %s seq %d)\n", res.ID, res.Subject, res.Stream, res.Sequence)
	return nil
}

func parseBusSince(s string, now time.Time) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return now.Add(-d), nil
	}
	return time.Time{}, fmt.Errorf("since %q: want an RFC 3339 time or duration like 15m", s)
}

func formatBytes(b uint64) string {
	switch {
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(b)/(1<<10))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func formatRetention(d time.Duration) string {
	if d <= 0 {
		return "unlimited"
	}
	if d%(24*time.Hour) == 0 {
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	}
	return d.String()
}

func compactPayload(r bus.EventRecord) string {
	s := strings.TrimSpace(string(r.Event.Data))
	if s == "" {
		s = strings.TrimSpace(r.Raw)
	}
	if len(s) > 100 {
		return esc(s[:97]) + "..."
	}
	if s == "" {
		return "{}"
	}
	return esc(s)
}
