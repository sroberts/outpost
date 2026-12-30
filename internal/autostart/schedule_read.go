package autostart

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// Every is how far apart a cadence's runs are.
func (c Cadence) Every() time.Duration {
	switch c {
	case Hourly:
		return time.Hour
	case Weekly:
		return 7 * 24 * time.Hour
	default:
		return 24 * time.Hour
	}
}

// ReadBackupSchedules reads back the scheduled backups installed under
// label, at user and system scope, from the files WriteBackupUnits wrote.
// None installed is no error. A file that's there but can't be read as one
// of ours is skipped, since the answer is only used to say whether backups
// look overdue.
func ReadBackupSchedules(goos, label string) ([]BackupSchedule, error) {
	sched, err := SchedulerFor(goos)
	if err != nil {
		return nil, err
	}
	var out []BackupSchedule
	for _, scope := range []Scope{User, System} {
		path, err := sched.BackupUnitPath(BackupSchedule{Config: Config{Label: label, Scope: scope}})
		if err != nil {
			continue
		}
		body, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return out, err
		}
		var b BackupSchedule
		switch goos {
		case "darwin":
			b, err = parseLaunchdBackup(string(body))
		default:
			var service []byte
			service, err = os.ReadFile(strings.TrimSuffix(path, ".timer") + ".service")
			if err == nil {
				b, err = parseSystemdBackup(string(body), string(service))
			}
		}
		if err != nil {
			continue
		}
		b.Label, b.Scope = label, scope
		out = append(out, b)
	}
	return out, nil
}

// parseLaunchdBackup reads what RenderBackup wrote: ProgramArguments and
// StartCalendarInterval, where an absent Hour means hourly and a Weekday
// weekly.
func parseLaunchdBackup(body string) (BackupSchedule, error) {
	dec := xml.NewDecoder(strings.NewReader(body))
	var (
		b        BackupSchedule
		args     []string
		cal      = map[string]int{}
		path     []string // the open elements
		key      string   // the top dict's key being read
		calKey   string
		text     strings.Builder
		sawCal   bool
		depthTop = -1
	)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return b, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			path = append(path, t.Name.Local)
			text.Reset()
			if t.Name.Local == "dict" && depthTop < 0 {
				depthTop = len(path)
			}
		case xml.CharData:
			text.Write(t)
		case xml.EndElement:
			v := strings.TrimSpace(text.String())
			depth := len(path)
			switch {
			case t.Name.Local == "key" && depth == depthTop+1:
				key = v
			case t.Name.Local == "string" && key == "ProgramArguments" && depth == depthTop+2:
				args = append(args, text.String())
			case t.Name.Local == "key" && key == "StartCalendarInterval" && depth == depthTop+2:
				calKey, sawCal = v, true
			case t.Name.Local == "integer" && key == "StartCalendarInterval" && depth == depthTop+2:
				n, err := strconv.Atoi(v)
				if err != nil {
					return b, err
				}
				cal[calKey] = n
			}
			path = path[:len(path)-1]
			text.Reset()
		}
	}
	if !sawCal {
		return b, errors.New("no StartCalendarInterval")
	}
	b.Minute, b.Hour = cal["Minute"], cal["Hour"]
	_, hasHour := cal["Hour"]
	_, hasDay := cal["Weekday"]
	switch {
	case hasDay:
		b.Cadence = Weekly
	case hasHour:
		b.Cadence = Daily
	default:
		b.Cadence = Hourly
	}
	return b, fillFromArgs(&b, args)
}

// parseSystemdBackup reads the timer's OnCalendar, as onCalendar writes it,
// and the service's ExecStart.
func parseSystemdBackup(timer, service string) (BackupSchedule, error) {
	var b BackupSchedule
	cal := unitValue(timer, "OnCalendar")
	if cal == "" {
		return b, errors.New("no OnCalendar")
	}
	fields := strings.Fields(cal)
	clock := fields[len(fields)-1]
	parts := strings.Split(clock, ":")
	if len(parts) < 2 {
		return b, fmt.Errorf("OnCalendar %q", cal)
	}
	b.Minute, _ = strconv.Atoi(parts[1])
	switch {
	case len(fields) == 3:
		b.Cadence = Weekly
	case parts[0] == "*":
		b.Cadence = Hourly
	default:
		b.Cadence = Daily
	}
	if b.Cadence != Hourly {
		b.Hour, _ = strconv.Atoi(parts[0])
	}
	args, err := splitExec(unitValue(service, "ExecStart"))
	if err != nil {
		return b, err
	}
	return b, fillFromArgs(&b, args)
}

// fillFromArgs reads args as BackupSchedule.args writes them:
// <binary> --home <home> backup [service].
func fillFromArgs(b *BackupSchedule, args []string) error {
	if len(args) < 4 || args[1] != "--home" || args[3] != "backup" {
		return fmt.Errorf("not a scheduled backup: %q", args)
	}
	b.Binary, b.Home = args[0], args[2]
	if len(args) > 4 {
		b.Service = args[4]
	}
	return nil
}

func unitValue(unit, key string) string {
	for _, line := range strings.Split(unit, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// splitExec undoes systemdQuote: words split on spaces, with double quotes
// holding a word together and backslash escaping within them.
func splitExec(s string) ([]string, error) {
	var (
		out    []string
		cur    strings.Builder
		quoted bool
		inWord bool
	)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quoted && c == '\\' && i+1 < len(s):
			i++
			if s[i] == 'n' {
				cur.WriteByte('\n')
			} else {
				cur.WriteByte(s[i])
			}
		case c == '%' && i+1 < len(s) && s[i+1] == '%':
			i++
			cur.WriteByte('%')
			inWord = true
		case c == '"':
			quoted, inWord = !quoted, true
		case !quoted && (c == ' ' || c == '\t'):
			if inWord {
				out = append(out, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteByte(c)
			inWord = true
		}
	}
	if quoted {
		return nil, fmt.Errorf("unterminated quote in %q", s)
	}
	if inWord {
		out = append(out, cur.String())
	}
	return out, nil
}

// BackupUnitName is the systemd unit a scheduled backup runs as, for
// pointing someone at its journal.
func BackupUnitName(label string) string { return backupUnit(label) }
