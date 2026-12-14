package parser

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	priRegex      = regexp.MustCompile(`^<(\d+)>`)
	rfc5424Prefix = regexp.MustCompile(`^<(\d+)>(\d+)\s+(\S+)\s+(\S+)\s+(\S+)\s+(\S+)\s+(\S+)\s*(.*)$`)
)

// ParseSyslogOrText parses RFC 5424 syslog, RFC 3164 syslog, generic timestamped text+logfmt,
// or marks non-timestamped lines as multiline continuations.
func ParseSyslogOrText(line string, det *TimestampDetector) ParsedRecord {
	if det == nil {
		det = NewTimestampDetector(time.Time{})
	}
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return ParsedRecord{Format: FormatText, IsContinuation: true, Severity: SeverityUnknown, Message: line}
	}

	// 1. Attempt RFC 5424: <PRI>VERSION TIMESTAMP HOSTNAME APP-NAME PROCID MSGID [STRUCTURED-DATA] MSG
	if m := rfc5424Prefix.FindStringSubmatch(trimmed); m != nil {
		pri, _ := strconv.Atoi(m[1])
		_, sev := SeverityFromSyslogPRI(pri)
		tsToken := m[3]
		host := nilDash(m[4])
		app := nilDash(m[5])
		procID := nilDash(m[6])
		msgID := nilDash(m[7])
		rest := strings.TrimSpace(m[8])

		ts, layout, raw, ok := det.ParseValue(tsToken)
		if ok || tsToken == "-" {
			fields := make(map[string]any)
			if msgID != "" {
				fields["msgid"] = msgID
			}

			restMsg := rest
			if strings.HasPrefix(rest, "[") {
				restMsg = parseAllSDBlocks(rest, fields)
			} else if strings.HasPrefix(rest, "- ") || rest == "-" {
				restMsg = strings.TrimSpace(strings.TrimPrefix(rest, "-"))
			}

			for k, v := range parseLogfmt(restMsg) {
				fields[k] = v
			}

			return ParsedRecord{
				Format:          FormatSyslog5424,
				Timestamp:       ts,
				HasTimestamp:    ok,
				TimestampLayout: layout,
				RawTimestamp:    raw,
				Severity:        sev,
				Host:            host,
				Service:         app,
				PID:             procID,
				Message:         restMsg,
				Fields:          fields,
			}
		}
	}

	// 2. Check optional <PRI> + leading timestamp.
	rest := trimmed
	pri := -1
	if m := priRegex.FindStringSubmatch(trimmed); m != nil {
		pri, _ = strconv.Atoi(m[1])
		rest = strings.TrimSpace(trimmed[len(m[0]):])
	}

	ts, layout, raw, restAfterTS, ok := det.ExtractLeadingTimestamp(rest)
	if !ok {
		return ParsedRecord{
			Format:         FormatText,
			IsContinuation: true,
			Severity:       SeverityUnknown,
			Message:        line,
		}
	}

	// 3. RFC 3164 BSD syslog: leading "rfc3164" timestamp (or explicit <PRI>) + [HOST] APP[PID]: MSG
	if layout == "rfc3164" || pri != -1 {
		host := ""
		afterHost := restAfterTS
		if idx := strings.IndexByte(afterHost, ' '); idx != -1 {
			firstTok := afterHost[:idx]
			// If the first token ends with ':', treat this as a hostless RFC 3164 line.
			if strings.HasSuffix(firstTok, ":") {
				afterHost = strings.TrimSpace(afterHost)
			} else {
				host = firstTok
				afterHost = strings.TrimSpace(afterHost[idx+1:])
			}
		} else if !strings.HasSuffix(afterHost, ":") {
			host = afterHost
			afterHost = ""
		}

		app, pid, msg := parseSyslogTag(afterHost)
		fields := parseLogfmt(msg)
		sev := SeverityUnknown
		if pri != -1 {
			_, sev = SeverityFromSyslogPRI(pri)
		} else {
			sev = inferSeverityFromMsg(msg)
			if sev == SeverityUnknown {
				sev = SeverityInfo
			}
		}

		return ParsedRecord{
			Format:          FormatSyslog3164,
			Timestamp:       ts,
			HasTimestamp:    true,
			TimestampLayout: layout,
			RawTimestamp:    raw,
			Severity:        sev,
			Host:            host,
			Service:         app,
			PID:             pid,
			Message:         msg,
			Fields:          fields,
		}
	}

	// 4. Generic timestamped text + logfmt.
	rem := strings.TrimSpace(restAfterTS)
	sev := SeverityUnknown

	if strings.HasPrefix(rem, "[") {
		if idx := strings.IndexByte(rem, ']'); idx != -1 {
			if s := NormalizeSeverity(rem[1:idx]); s != SeverityUnknown {
				sev = s
				rem = strings.TrimSpace(rem[idx+1:])
			}
		}
	} else if idx := strings.IndexByte(rem, ':'); idx > 0 && idx < 16 && !strings.ContainsAny(rem[:idx], " =/") &&
		(idx+1 == len(rem) || rem[idx+1] == ' ' || rem[idx+1] == '\t') {
		if s := NormalizeSeverity(rem[:idx]); s != SeverityUnknown {
			sev = s
			rem = strings.TrimSpace(rem[idx+1:])
		}
	} else if sp := strings.IndexByte(rem, ' '); sp > 0 {
		if s := NormalizeSeverity(rem[:sp]); s != SeverityUnknown {
			sev = s
			rem = strings.TrimSpace(rem[sp+1:])
		}
	}

	svc := ""
	if idx := strings.IndexByte(rem, ':'); idx > 0 && !strings.ContainsAny(rem[:idx], " =/") &&
		(idx+1 == len(rem) || rem[idx+1] == ' ' || rem[idx+1] == '\t') {
		svc = rem[:idx]
		rem = strings.TrimSpace(rem[idx+1:])
	}

	fields := parseLogfmt(rem)
	if sev == SeverityUnknown {
		for _, k := range []string{"level", "severity", "lvl"} {
			if rawLevel, ok := fields[k].(string); ok {
				if s := NormalizeSeverity(rawLevel); s != SeverityUnknown {
					sev = s
					break
				}
			}
		}
	}
	if sev == SeverityUnknown {
		sev = inferSeverityFromMsg(rem)
	}

	return ParsedRecord{
		Format:          FormatText,
		Timestamp:       ts,
		HasTimestamp:    true,
		TimestampLayout: layout,
		RawTimestamp:    raw,
		Severity:        sev,
		Service:         svc,
		Message:         rem,
		Fields:          fields,
	}
}

// Parser wraps a TimestampDetector to parse heterogeneous log lines sequentially.
//
// Parser is not safe for concurrent use across multiple goroutines; create one
// instance per file or goroutine.
type Parser struct {
	det *TimestampDetector
}

// NewParser creates a new Parser with the given reference time for RFC 3164 year inference.
func NewParser(refTime time.Time) *Parser {
	return &Parser{det: NewTimestampDetector(refTime)}
}

// ParseLine parses a single log line, attempting JSONL first, then access log, then syslog or text.
func (p *Parser) ParseLine(line string) ParsedRecord {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "{") {
		if pr, ok := ParseJSONL(trimmed, p.det); ok {
			return pr
		}
	}
	if pr, ok := ParseAccessLogLineWithDetector(trimmed, p.det); ok {
		return pr
	}
	return ParseSyslogOrText(line, p.det)
}

func nilDash(s string) string {
	if s == "-" {
		return ""
	}
	return s
}

func parseSyslogTag(s string) (app, pid, msg string) {
	colon := strings.IndexByte(s, ':')
	if colon == -1 {
		return "", "", s
	}
	if colon+1 < len(s) && s[colon+1] != ' ' && s[colon+1] != '\t' {
		return "", "", s
	}
	tag := s[:colon]
	if strings.ContainsRune(tag, ' ') {
		return "", "", s
	}
	msg = strings.TrimSpace(s[colon+1:])
	if open := strings.IndexByte(tag, '['); open > 0 && strings.HasSuffix(tag, "]") {
		app = tag[:open]
		pid = tag[open+1 : len(tag)-1]
	} else {
		app = tag
	}
	return app, pid, msg
}

// parseAllSDBlocks scans contiguous RFC 5424 structured-data blocks, respecting
// quoted strings and escaped '\]' / '\"' / '\\' sequences, and returns the remaining message.
func parseAllSDBlocks(s string, fields map[string]any) string {
	i := 0
	for i < len(s) && s[i] == '[' {
		inQuotes := false
		j := i + 1
		closed := false
		for j < len(s) {
			if s[j] == '\\' && j+1 < len(s) {
				j += 2
				continue
			}
			if s[j] == '"' {
				inQuotes = !inQuotes
			} else if s[j] == ']' && !inQuotes {
				closed = true
				break
			}
			j++
		}
		if !closed {
			break
		}
		parseSDBlock(s[i:j+1], fields)
		i = j + 1
		for i < len(s) && s[i] == ' ' {
			i++
		}
	}
	return strings.TrimSpace(s[i:])
}

func parseSDBlock(block string, fields map[string]any) {
	if len(block) < 2 {
		return
	}
	inner := strings.TrimSpace(block[1 : len(block)-1])
	if inner == "" {
		return
	}
	sp := strings.IndexByte(inner, ' ')
	if sp == -1 {
		return
	}
	id := inner[:sp]
	kvPart := strings.TrimSpace(inner[sp+1:])
	for k, v := range parseLogfmt(kvPart) {
		fields["sd."+id+"."+k] = v
		if _, exists := fields[k]; !exists {
			fields[k] = v
		}
	}
}

func isValidLogfmtKey(key string) bool {
	if key == "" {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if isAlphaNum || c == '_' || c == '-' || c == '.' {
			continue
		}
		return false
	}
	return true
}

// parseLogfmt scans s for key=value (and key="quoted value") pairs, skipping prose tokens
// and unescaping \" / \' / \\ / \] inside quoted values.
func parseLogfmt(s string) map[string]any {
	fields := make(map[string]any)
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			break
		}
		start := i
		eq := -1
		for i < len(s) && s[i] != ' ' && s[i] != '\t' {
			if s[i] == '=' {
				eq = i
				break
			}
			i++
		}
		if eq <= start {
			for i < len(s) && s[i] != ' ' && s[i] != '\t' {
				i++
			}
			continue
		}
		key := s[start:eq]
		valStart := eq + 1
		if valStart < len(s) && (s[valStart] == '"' || s[valStart] == '\'') {
			quote := s[valStart]
			var sb strings.Builder
			j := valStart + 1
			for j < len(s) && s[j] != quote {
				if s[j] == '\\' && j+1 < len(s) {
					sb.WriteByte(s[j+1])
					j += 2
					continue
				}
				sb.WriteByte(s[j])
				j++
			}
			if j < len(s) && s[j] == quote {
				j++
			}
			i = j
			if isValidLogfmtKey(key) {
				fields[key] = sb.String()
			}
		} else {
			j := valStart
			for j < len(s) && s[j] != ' ' && s[j] != '\t' {
				j++
			}
			val := s[valStart:j]
			i = j
			if isValidLogfmtKey(key) {
				fields[key] = val
			}
		}
	}
	return fields
}

func inferSeverityFromMsg(msg string) Severity {
	for _, tok := range strings.Fields(msg) {
		if strings.ContainsRune(tok, '=') {
			continue
		}
		cleaned := strings.Trim(tok, "[]():,;!?\"'")
		if sev := NormalizeSeverity(cleaned); sev != SeverityUnknown {
			return sev
		}
		if strings.EqualFold(cleaned, "failed") || strings.EqualFold(cleaned, "failure") {
			return SeverityError
		}
	}
	return SeverityUnknown
}
