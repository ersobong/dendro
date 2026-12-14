package parser

import (
	"testing"
	"time"
)

func TestIsAccessLogLine(t *testing.T) {
	tests := []struct {
		name string
		line string
		want bool
	}{
		{
			name: "valid CLF",
			line: `192.0.2.10 - alice [14/Dec/2026:10:00:00 +0000] "GET /index.html HTTP/1.1" 200 1024`,
			want: true,
		},
		{
			name: "valid Combined",
			line: `198.51.100.25 - - [14/Dec/2026:10:05:00 -0500] "POST /api/login?next=%2Fdashboard HTTP/1.1" 401 512 "https://example.com/login" "Mozilla/5.0"`,
			want: true,
		},
		{
			name: "valid IPv6 unbracketed",
			line: `2001:db8::1 - - [14/Dec/2026:10:00:00 +0200] "GET /health HTTP/1.1" 502 -`,
			want: true,
		},
		{
			name: "valid IPv6 bracketed",
			line: `[2001:db8::1] - - [14/Dec/2026:10:00:00 +0200] "GET /health HTTP/1.1" 200 42`,
			want: true,
		},
		{
			name: "empty line",
			line: "",
			want: false,
		},
		{
			name: "JSONL",
			line: `{"timestamp":"2026-12-14T10:00:00Z","level":"info","msg":"ok"}`,
			want: false,
		},
		{
			name: "RFC5424 syslog",
			line: `<38>1 2026-12-14T10:00:00Z host.example.com sshd 1234 - - Failed password`,
			want: false,
		},
		{
			name: "RFC3164 syslog",
			line: `Dec 14 10:00:00 host.example.com sshd[1234]: Failed password`,
			want: false,
		},
		{
			name: "generic timestamped text",
			line: `2026-12-14T10:00:00Z INFO gateway: request completed status=200`,
			want: false,
		},
		{
			name: "invalid status 999",
			line: `192.0.2.10 - - [14/Dec/2026:10:00:00 +0000] "GET / HTTP/1.1" 999 100`,
			want: false,
		},
		{
			name: "unclosed quote",
			line: `192.0.2.10 - - [14/Dec/2026:10:00:00 +0000] "GET / HTTP/1.1 200 100`,
			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsAccessLogLine(tc.line); got != tc.want {
				t.Fatalf("IsAccessLogLine(%q) = %v, want %v", tc.line, got, tc.want)
			}
		})
	}
}

func TestParseAccessLogLine_Table(t *testing.T) {
	tests := []struct {
		name         string
		line         string
		wantOK       bool
		wantTime     time.Time
		wantSev      Severity
		wantHost     string
		wantMsg      string
		wantFields   map[string]any
		absentFields []string
	}{
		{
			name:     "CLF with ident and auth_user",
			line:     `192.0.2.10 identd alice [14/Dec/2026:10:00:00 +0000] "GET /index.html HTTP/1.1" 200 1024`,
			wantOK:   true,
			wantTime: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC),
			wantSev:  SeverityInfo,
			wantHost: "192.0.2.10",
			wantMsg:  "GET /index.html 200 (1024B)",
			wantFields: map[string]any{
				"remote_ip": "192.0.2.10",
				"ident":     "identd",
				"auth_user": "alice",
				"method":    "GET",
				"path":      "/index.html",
				"protocol":  "HTTP/1.1",
				"status":    "200",
				"bytes":     int64(1024),
			},
			absentFields: []string{"referer", "user_agent"},
		},
		{
			name:     "Combined with negative timezone offset and query string",
			line:     `198.51.100.25 - - [14/Dec/2026:10:05:00 -0500] "POST /api/login?next=%2Fdashboard HTTP/1.1" 401 512 "https://example.com/login" "Mozilla/5.0 (X11; Linux x86_64)"`,
			wantOK:   true,
			wantTime: time.Date(2026, 12, 14, 15, 5, 0, 0, time.UTC),
			wantSev:  SeverityWarn,
			wantHost: "198.51.100.25",
			wantMsg:  "POST /api/login?next=%2Fdashboard 401 (512B)",
			wantFields: map[string]any{
				"remote_ip":  "198.51.100.25",
				"method":     "POST",
				"path":       "/api/login?next=%2Fdashboard",
				"protocol":   "HTTP/1.1",
				"status":     "401",
				"bytes":      int64(512),
				"referer":    "https://example.com/login",
				"user_agent": "Mozilla/5.0 (X11; Linux x86_64)",
			},
			absentFields: []string{"ident", "auth_user"},
		},
		{
			name:     "IPv6 with +0200 offset, 502 ERROR, dash bytes",
			line:     `2001:db8::1 - - [14/Dec/2026:10:00:00 +0200] "GET /api/upstream HTTP/2.0" 502 -`,
			wantOK:   true,
			wantTime: time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC),
			wantSev:  SeverityError,
			wantHost: "2001:db8::1",
			wantMsg:  "GET /api/upstream 502",
			wantFields: map[string]any{
				"remote_ip": "2001:db8::1",
				"method":    "GET",
				"path":      "/api/upstream",
				"protocol":  "HTTP/2.0",
				"status":    "502",
			},
			absentFields: []string{"bytes", "ident", "auth_user", "referer", "user_agent"},
		},
		{
			name:     "Bracketed IPv6 and 304 INFO",
			line:     `[2001:db8::1] - - [14/Dec/2026:10:00:00 +0000] "GET /static/app.js HTTP/1.1" 304 0 "-" "-"`,
			wantOK:   true,
			wantTime: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC),
			wantSev:  SeverityInfo,
			wantHost: "2001:db8::1",
			wantMsg:  "GET /static/app.js 304 (0B)",
			wantFields: map[string]any{
				"remote_ip": "2001:db8::1",
				"status":    "304",
				"bytes":     int64(0),
			},
			absentFields: []string{"referer", "user_agent"},
		},
		{
			name:     "Request path with spaces and Nginx kv extensions",
			line:     `203.0.113.7 - bob [14/Dec/2026:12:30:00 +0000] "GET /docs/my file.pdf HTTP/1.1" 200 4096 "https://example.com/" "curl/8.5.0" "198.51.100.9" request_time=0.123 upstream_addr=192.0.2.50:8080`,
			wantOK:   true,
			wantTime: time.Date(2026, 12, 14, 12, 30, 0, 0, time.UTC),
			wantSev:  SeverityInfo,
			wantHost: "203.0.113.7",
			wantMsg:  "GET /docs/my file.pdf 200 (4096B)",
			wantFields: map[string]any{
				"remote_ip":     "203.0.113.7",
				"auth_user":     "bob",
				"method":        "GET",
				"path":          "/docs/my file.pdf",
				"protocol":      "HTTP/1.1",
				"status":        "200",
				"bytes":         int64(4096),
				"referer":       "https://example.com/",
				"user_agent":    "curl/8.5.0",
				"forwarded_for": "198.51.100.9",
				"request_time":  "0.123",
				"upstream_addr": "192.0.2.50:8080",
			},
		},
		{
			name:     "Escaped quotes inside request and user_agent",
			line:     `192.0.2.77 - - [14/Dec/2026:10:00:00 +0000] "GET /search?q=\"hello\" HTTP/1.1" 200 128 "-" "CustomAgent/1.0 \"test\""`,
			wantOK:   true,
			wantTime: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC),
			wantSev:  SeverityInfo,
			wantHost: "192.0.2.77",
			wantMsg:  `GET /search?q="hello" 200 (128B)`,
			wantFields: map[string]any{
				"remote_ip":  "192.0.2.77",
				"method":     "GET",
				"path":       `/search?q="hello"`,
				"protocol":   "HTTP/1.1",
				"status":     "200",
				"bytes":      int64(128),
				"user_agent": `CustomAgent/1.0 "test"`,
			},
			absentFields: []string{"referer", "request_time"},
		},
		{
			name:     "Trailing NaN and Inf rejected as request_time",
			line:     `192.0.2.78 - - [14/Dec/2026:10:00:00 +0000] "GET /ok HTTP/1.1" 200 64 "-" "curl/8.5.0" NaN`,
			wantOK:   true,
			wantTime: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC),
			wantSev:  SeverityInfo,
			wantHost: "192.0.2.78",
			wantMsg:  "GET /ok 200 (64B)",
			wantFields: map[string]any{
				"remote_ip":  "192.0.2.78",
				"status":     "200",
				"bytes":      int64(64),
				"user_agent": "curl/8.5.0",
			},
			absentFields: []string{"request_time"},
		},
		{
			name:     "Trailing Inf rejected as request_time",
			line:     `192.0.2.79 - - [14/Dec/2026:10:00:00 +0000] "GET /ok HTTP/1.1" 200 64 "-" "curl/8.5.0" +Inf`,
			wantOK:   true,
			wantTime: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC),
			wantSev:  SeverityInfo,
			wantHost: "192.0.2.79",
			wantMsg:  "GET /ok 200 (64B)",
			wantFields: map[string]any{
				"remote_ip":  "192.0.2.79",
				"status":     "200",
				"bytes":      int64(64),
				"user_agent": "curl/8.5.0",
			},
			absentFields: []string{"request_time"},
		},
		{
			name:     "Dash malformed request line",
			line:     `192.0.2.99 - - [14/Dec/2026:10:00:00 +0000] "-" 400 0`,
			wantOK:   true,
			wantTime: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC),
			wantSev:  SeverityWarn,
			wantHost: "192.0.2.99",
			wantMsg:  "HTTP 400 (0B)",
			wantFields: map[string]any{
				"remote_ip": "192.0.2.99",
				"status":    "400",
				"bytes":     int64(0),
			},
			absentFields: []string{"method", "path", "protocol"},
		},
		{
			name:   "Non-matching JSONL",
			line:   `{"timestamp":"2026-12-14T10:00:00Z","message":"hello"}`,
			wantOK: false,
		},
		{
			name:   "Non-matching invalid timestamp",
			line:   `192.0.2.10 - - [not-a-timestamp] "GET / HTTP/1.1" 200 10`,
			wantOK: false,
		},
		{
			name:   "Non-matching negative bytes",
			line:   `192.0.2.10 - - [14/Dec/2026:10:00:00 +0000] "GET / HTTP/1.1" 200 -5`,
			wantOK: false,
		},
	}

	p := NewParser(time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC))
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec, ok := ParseAccessLogLine(tc.line)
			if ok != tc.wantOK {
				t.Fatalf("ParseAccessLogLine ok = %v, want %v", ok, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			if rec.Format != FormatAccessLog {
				t.Errorf("Format = %q, want %q", rec.Format, FormatAccessLog)
			}
			if !rec.HasTimestamp || !rec.Timestamp.Equal(tc.wantTime) || rec.Timestamp.Location() != time.UTC {
				t.Errorf("Timestamp = %v (loc=%v), want %v UTC", rec.Timestamp, rec.Timestamp.Location(), tc.wantTime)
			}
			if rec.Severity != tc.wantSev {
				t.Errorf("Severity = %q, want %q", rec.Severity, tc.wantSev)
			}
			if rec.Host != tc.wantHost {
				t.Errorf("Host = %q, want %q", rec.Host, tc.wantHost)
			}
			if rec.Service != "http" {
				t.Errorf("Service = %q, want %q", rec.Service, "http")
			}
			if rec.Message != tc.wantMsg {
				t.Errorf("Message = %q, want %q", rec.Message, tc.wantMsg)
			}
			for k, wantVal := range tc.wantFields {
				if gotVal, exists := rec.Fields[k]; !exists || gotVal != wantVal {
					t.Errorf("Fields[%q] = %#v (exists=%v), want %#v", k, gotVal, exists, wantVal)
				}
			}
			for _, k := range tc.absentFields {
				if val, exists := rec.Fields[k]; exists {
					t.Errorf("expected Fields[%q] to be omitted, got %#v", k, val)
				}
			}

			// Verify Parser.ParseLine also routes to FormatAccessLog cleanly.
			routed := p.ParseLine(tc.line)
			if routed.Format != FormatAccessLog || routed.Severity != tc.wantSev {
				t.Errorf("Parser.ParseLine format=%q sev=%q, want access_log/%q", routed.Format, routed.Severity, tc.wantSev)
			}
		})
	}
}
