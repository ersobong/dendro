package parser

import (
	"fmt"
	"math"
	"net"
	"strconv"
	"strings"
	"time"
)

// IsAccessLogLine reports whether line matches Apache/Nginx Common or Combined Log Format.
func IsAccessLogLine(line string) bool {
	_, ok := ParseAccessLogLine(line)
	return ok
}

// ParseAccessLogLine parses a single Apache/Nginx Common or Combined access log line.
func ParseAccessLogLine(line string) (ParsedRecord, bool) {
	return ParseAccessLogLineWithDetector(line, nil)
}

// ParseAccessLogLineWithDetector parses an Apache/Nginx access log line using the provided TimestampDetector.
func ParseAccessLogLineWithDetector(line string, det *TimestampDetector) (ParsedRecord, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || trimmed[0] == '{' || trimmed[0] == '<' {
		return ParsedRecord{}, false
	}

	// 1. Remote IP / Host
	hostTok, rest, ok := nextSpaceToken(trimmed)
	if !ok {
		return ParsedRecord{}, false
	}
	host := hostTok
	if strings.HasPrefix(hostTok, "[") {
		if !strings.HasSuffix(hostTok, "]") {
			return ParsedRecord{}, false
		}
		inner := hostTok[1 : len(hostTok)-1]
		if net.ParseIP(inner) == nil {
			return ParsedRecord{}, false
		}
		host = inner
	}

	// 2. Ident and AuthUser
	ident, rest, ok := nextSpaceToken(rest)
	if !ok || strings.HasPrefix(ident, "[") || strings.HasPrefix(ident, `"`) {
		return ParsedRecord{}, false
	}
	authUser, rest, ok := nextSpaceToken(rest)
	if !ok || strings.HasPrefix(authUser, "[") || strings.HasPrefix(authUser, `"`) {
		return ParsedRecord{}, false
	}

	// 3. [Timestamp]
	rest = strings.TrimLeft(rest, " \t")
	if !strings.HasPrefix(rest, "[") {
		return ParsedRecord{}, false
	}
	closeBracket := strings.IndexByte(rest, ']')
	if closeBracket <= 1 {
		return ParsedRecord{}, false
	}
	rawTS := strings.TrimSpace(rest[1:closeBracket])
	if strings.ContainsRune(rawTS, '"') {
		return ParsedRecord{}, false
	}
	ts, tsLayout, ok := parseAccessLogTimestamp(rawTS, det)
	if !ok {
		return ParsedRecord{}, false
	}
	rest = strings.TrimLeft(rest[closeBracket+1:], " \t")

	// 4. "Request"
	if !strings.HasPrefix(rest, `"`) {
		return ParsedRecord{}, false
	}
	reqStr, rest, ok := scanQuotedString(rest)
	if !ok {
		return ParsedRecord{}, false
	}

	// 5. Status (100..599)
	statusStr, rest, ok := nextSpaceToken(rest)
	if !ok || len(statusStr) != 3 {
		return ParsedRecord{}, false
	}
	statusCode, err := strconv.Atoi(statusStr)
	if err != nil || statusCode < 100 || statusCode > 599 {
		return ParsedRecord{}, false
	}

	// 6. Bytes ("-" or non-negative integer)
	bytesStr, rest, ok := nextSpaceToken(rest)
	if !ok {
		return ParsedRecord{}, false
	}
	var bytesVal int64
	hasBytes := false
	if bytesStr != "-" {
		bytesVal, err = strconv.ParseInt(bytesStr, 10, 64)
		if err != nil || bytesVal < 0 {
			return ParsedRecord{}, false
		}
		hasBytes = true
	}

	// 7. Optional Combined fields ("referer" "user_agent") + trailing extensions
	rem := strings.TrimSpace(rest)
	var referer, userAgent, forwardedFor string
	if strings.HasPrefix(rem, `"`) {
		referer, rem, ok = scanQuotedString(rem)
		if !ok {
			return ParsedRecord{}, false
		}
		rem = strings.TrimSpace(rem)
		if strings.HasPrefix(rem, `"`) {
			userAgent, rem, ok = scanQuotedString(rem)
			if !ok {
				return ParsedRecord{}, false
			}
			rem = strings.TrimSpace(rem)
			if strings.HasPrefix(rem, `"`) {
				forwardedFor, rem, ok = scanQuotedString(rem)
				if !ok {
					return ParsedRecord{}, false
				}
				rem = strings.TrimSpace(rem)
			}
		}
	}

	fields := make(map[string]any)
	if rem != "" {
		kv := parseLogfmt(rem)
		for k, v := range kv {
			fields[k] = v
		}
		// Handle bare trailing Nginx $request_time float if no key=value pairs were present.
		if len(kv) == 0 && !strings.ContainsAny(rem, " \t") {
			if f, err := strconv.ParseFloat(rem, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				fields["request_time"] = rem
			}
		}
	}

	method, reqPath, protocol := parseHTTPRequestLine(reqStr)

	if host != "" && host != "-" {
		fields["remote_ip"] = host
	}
	if ident != "" && ident != "-" {
		fields["ident"] = ident
	}
	if authUser != "" && authUser != "-" {
		fields["auth_user"] = authUser
	}
	if method != "" {
		fields["method"] = method
	}
	if reqPath != "" {
		fields["path"] = reqPath
	}
	if protocol != "" {
		fields["protocol"] = protocol
	}
	fields["status"] = statusStr
	if hasBytes {
		fields["bytes"] = bytesVal
	}
	if referer != "" && referer != "-" {
		fields["referer"] = referer
	}
	if userAgent != "" && userAgent != "-" {
		fields["user_agent"] = userAgent
	}
	if forwardedFor != "" && forwardedFor != "-" {
		fields["forwarded_for"] = forwardedFor
	}

	sev := SeverityInfo
	switch {
	case statusCode >= 500:
		sev = SeverityError
	case statusCode >= 400:
		sev = SeverityWarn
	}

	msg := buildAccessLogMessage(method, reqPath, reqStr, statusStr, bytesStr, hasBytes)
	canonicalHost := host
	if canonicalHost == "-" {
		canonicalHost = ""
	}

	return ParsedRecord{
		Format:          FormatAccessLog,
		Timestamp:       ts,
		HasTimestamp:    true,
		TimestampLayout: tsLayout,
		RawTimestamp:    rawTS,
		Severity:        sev,
		Host:            canonicalHost,
		Service:         "http",
		Message:         msg,
		Fields:          fields,
	}, true
}

func nextSpaceToken(s string) (tok string, rest string, ok bool) {
	s = strings.TrimLeft(s, " \t")
	if s == "" {
		return "", "", false
	}
	idx := strings.IndexAny(s, " \t")
	if idx == -1 {
		return s, "", true
	}
	return s[:idx], s[idx+1:], true
}

func scanQuotedString(s string) (val string, rest string, ok bool) {
	if !strings.HasPrefix(s, `"`) {
		return "", s, false
	}
	var sb strings.Builder
	i := 1
	for i < len(s) {
		if s[i] == '\\' && i+1 < len(s) {
			sb.WriteByte(s[i+1])
			i += 2
			continue
		}
		if s[i] == '"' {
			return sb.String(), s[i+1:], true
		}
		sb.WriteByte(s[i])
		i++
	}
	return "", s, false
}

func parseAccessLogTimestamp(raw string, det *TimestampDetector) (time.Time, string, bool) {
	if det != nil {
		if ts, layout, _, ok := det.ParseValue(raw); ok {
			return ts.UTC(), layout, true
		}
	}
	for _, layout := range []string{
		"02/Jan/2006:15:04:05 -0700",
		"2/Jan/2006:15:04:05 -0700",
		"02/Jan/2006:15:04:05",
		time.RFC3339Nano,
	} {
		if t, err := time.Parse(layout, raw); err == nil {
			name := "apache_clf"
			if layout == time.RFC3339Nano {
				name = "rfc3339"
			}
			return t.UTC(), name, true
		}
	}
	return time.Time{}, "", false
}

func parseHTTPRequestLine(req string) (method, reqPath, protocol string) {
	trimmed := strings.TrimSpace(req)
	if trimmed == "" || trimmed == "-" {
		return "", "", ""
	}
	parts := strings.Fields(trimmed)
	switch len(parts) {
	case 0:
		return "", "", ""
	case 1:
		if isUpperASCII(parts[0]) {
			return parts[0], "", ""
		}
		return "", parts[0], ""
	case 2:
		return parts[0], parts[1], ""
	default:
		last := parts[len(parts)-1]
		if strings.HasPrefix(strings.ToUpper(last), "HTTP/") {
			return parts[0], strings.Join(parts[1:len(parts)-1], " "), last
		}
		return parts[0], strings.Join(parts[1:], " "), ""
	}
}

func isUpperASCII(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 'A' || s[i] > 'Z' {
			return false
		}
	}
	return true
}

func buildAccessLogMessage(method, reqPath, reqStr, statusStr, bytesStr string, hasBytes bool) string {
	base := ""
	switch {
	case method != "" && reqPath != "":
		base = method + " " + reqPath + " " + statusStr
	case reqStr != "" && reqStr != "-":
		base = reqStr + " " + statusStr
	default:
		base = "HTTP " + statusStr
	}
	if hasBytes {
		return fmt.Sprintf("%s (%sB)", base, bytesStr)
	}
	return base
}
