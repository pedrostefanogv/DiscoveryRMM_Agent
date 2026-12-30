package native

import (
	"bufio"
	"bytes"
	"strings"
	"time"
)

// whoSession holds a single session parsed from the output of `who`.
type whoSession struct {
	User    string
	TTY     string
	Host    string
	LogonAt time.Time
	HasTime bool
}

// parseWhoOutput parses output from `who` (preferring `LC_ALL=C who`).
// Supported timestamp formats:
//   - ISO:  "2026-12-29 14:30" or "2026-12-29 14:30:05"
//   - Unix: "Dec 29 14:30" or "Dec  2 08:15" (year inferred from now, rolling
//     back one year if the resulting date is more than 24h in the future)
func parseWhoOutput(out []byte, now time.Time) []whoSession {
	var sessions []whoSession
	loc := now.Location()
	if loc == nil {
		loc = time.Local
	}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] == "" {
			continue
		}
		s := whoSession{User: fields[0]}
		if len(fields) > 1 {
			s.TTY = fields[1]
		}
		if len(fields) >= 4 {
			if t, consumed, ok := parseWhoTimestamp(fields[2:], now, loc); ok {
				s.LogonAt = t
				s.HasTime = true
				rest := fields[2+consumed:]
				if len(rest) > 0 {
					s.Host = parseWhoHost(strings.Join(rest, " "))
				}
			} else {
				s.Host = parseWhoHost(strings.Join(fields[2:], " "))
			}
		} else if len(fields) == 3 {
			s.Host = parseWhoHost(fields[2])
		}
		sessions = append(sessions, s)
	}
	return sessions
}

func parseWhoTimestamp(fields []string, now time.Time, loc *time.Location) (time.Time, int, bool) {
	if len(fields) >= 2 {
		candidate := fields[0] + " " + fields[1]
		for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04"} {
			if t, err := time.ParseInLocation(layout, candidate, loc); err == nil {
				return t, 2, true
			}
		}
	}
	if len(fields) >= 3 {
		candidate := fields[0] + " " + fields[1] + " " + fields[2]
		if t, err := time.ParseInLocation("Jan _2 15:04", candidate, loc); err == nil {
			resolved := time.Date(now.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, loc)
			if resolved.After(now.Add(24 * time.Hour)) {
				resolved = resolved.AddDate(-1, 0, 0)
			}
			return resolved, 3, true
		}
	}
	return time.Time{}, 0, false
}

func parseWhoHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "(") && strings.HasSuffix(raw, ")") && len(raw) >= 2 {
		raw = strings.TrimSpace(raw[1 : len(raw)-1])
	}
	return raw
}
