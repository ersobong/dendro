package parser

import (
	"testing"
	"time"
)

func TestParseCSVHeader(t *testing.T) {
	tests := []struct {
		name   string
		line   string
		comma  rune
		want   []string
		wantOK bool
	}{
		{
			name:   "standard CSV header with BOM and spaces",
			line:   "\ufeff timestamp , level , service , message ",
			comma:  ',',
			want:   []string{"timestamp", "level", "service", "message"},
			wantOK: true,
		},
		{
			name:   "standard TSV header",
			line:   "event_time\tlog_level\thostname\tmsg\tlatency_ms",
			comma:  '\t',
			want:   []string{"event_time", "log_level", "hostname", "msg", "latency_ms"},
			wantOK: true,
		},
		{
			name:   "single column rejected",
			line:   "timestamp",
			comma:  ',',
			wantOK: false,
		},
		{
			name:   "empty line rejected",
			line:   "   ",
			comma:  ',',
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseCSVHeader(tc.line, tc.comma)
			if ok != tc.wantOK {
				t.Fatalf("ParseCSVHeader ok = %v, want %v", ok, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			if len(got) != len(tc.want) {
				t.Fatalf("len(headers) = %d, want %d (%v)", len(got), len(tc.want), got)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Errorf("header[%d] = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestParseCSVRow_Table(t *testing.T) {
	t.Run("CSV with quoted commas, aliases, empty cells, and dynamic fields", func(t *testing.T) {
		headers := []string{"@timestamp", "lvl", "app", "computer", "process_id", "summary", "remote_ip", "note"}
		line := `2026-12-14T10:15:00-05:00,warning,auth-api,web-01,4120,"Token expired, retry scheduled",192.0.2.44,`
		rec, ok := ParseCSVRow(line, headers, ',', FormatCSV)
		if !ok {
			t.Fatalf("ParseCSVRow failed")
		}
		if rec.Format != FormatCSV {
			t.Errorf("Format = %q, want %q", rec.Format, FormatCSV)
		}
		wantTS := time.Date(2026, 12, 14, 15, 15, 0, 0, time.UTC)
		if !rec.HasTimestamp || !rec.Timestamp.Equal(wantTS) {
			t.Errorf("Timestamp = %v, want %v", rec.Timestamp, wantTS)
		}
		if rec.Severity != SeverityWarn {
			t.Errorf("Severity = %q, want %q", rec.Severity, SeverityWarn)
		}
		if rec.Service != "auth-api" || rec.Host != "web-01" || rec.PID != "4120" {
			t.Errorf("unexpected canonical fields: svc=%q host=%q pid=%q", rec.Service, rec.Host, rec.PID)
		}
		if rec.Message != "Token expired, retry scheduled" {
			t.Errorf("Message = %q, want %q", rec.Message, "Token expired, retry scheduled")
		}
		if rec.Fields["remote_ip"] != "192.0.2.44" {
			t.Errorf("Fields[remote_ip] = %#v, want 192.0.2.44", rec.Fields["remote_ip"])
		}
		if _, exists := rec.Fields["note"]; exists {
			t.Errorf("expected empty cell 'note' to be omitted from Fields")
		}
	})

	t.Run("TSV without message column synthesizes message and detects fallback timestamp", func(t *testing.T) {
		headers := []string{"recorded", "severity", "component", "status", "remote_ip"}
		line := "2026-12-14 16:00:00Z\tERROR\tedge-gw\t502\t198.51.100.8"
		rec, ok := ParseCSVRow(line, headers, '\t', FormatTSV)
		if !ok {
			t.Fatalf("ParseCSVRow TSV failed")
		}
		if rec.Format != FormatTSV || rec.Severity != SeverityError || rec.Service != "edge-gw" {
			t.Fatalf("unexpected TSV record: %+v", rec)
		}
		if !rec.HasTimestamp || !rec.Timestamp.Equal(time.Date(2026, 12, 14, 16, 0, 0, 0, time.UTC)) {
			t.Errorf("fallback timestamp = %v, want 2026-12-14T16:00:00Z", rec.Timestamp)
		}
		if rec.Message != "status=502 remote_ip=198.51.100.8" {
			t.Errorf("synthesized Message = %q, want %q", rec.Message, "status=502 remote_ip=198.51.100.8")
		}
	})

	t.Run("LazyQuotes tolerates unescaped inner quote", func(t *testing.T) {
		headers := []string{"timestamp", "level", "message"}
		line := `2026-12-14T10:00:00Z,info,user "alice" logged in`
		rec, ok := ParseCSVRow(line, headers, ',', FormatCSV)
		if !ok {
			t.Fatalf("expected LazyQuotes to parse line")
		}
		if rec.Message != `user "alice" logged in` {
			t.Errorf("Message = %q", rec.Message)
		}
	})

	t.Run("10+-digit event_id and metric columns not misparsed as Unix epoch timestamp", func(t *testing.T) {
		headers := []string{"event_id", "user_id", "duration_ms", "level", "message"}
		line := "1700000001,9876543210,1234567890,info,completed job"
		rec, ok := ParseCSVRow(line, headers, ',', FormatCSV)
		if !ok {
			t.Fatalf("ParseCSVRow failed")
		}
		if rec.HasTimestamp {
			t.Errorf("expected HasTimestamp=false when only ID/metric 10-digit columns exist, got %v (%s)", rec.Timestamp, rec.RawTimestamp)
		}
		if rec.Fields["event_id"] != "1700000001" || rec.Fields["user_id"] != "9876543210" || rec.Fields["duration_ms"] != "1234567890" {
			t.Errorf("unexpected dynamic fields: %+v", rec.Fields)
		}
	})
}

func TestDetectDelimitedFormat(t *testing.T) {
	tests := []struct {
		name       string
		filename   string
		lines      []string
		wantOK     bool
		wantFormat string
		wantComma  rune
	}{
		{
			name:       "explicit .csv extension",
			filename:   "events.csv",
			lines:      []string{"timestamp,level,service,message", "2026-12-14T10:00:00Z,INFO,api,started"},
			wantOK:     true,
			wantFormat: FormatCSV,
			wantComma:  ',',
		},
		{
			name:       "explicit .tsv extension",
			filename:   "audit.tsv",
			lines:      []string{"timestamp\tlevel\tservice\tmessage", "2026-12-14T10:00:00Z\tWARN\tauth\tdenied"},
			wantOK:     true,
			wantFormat: FormatTSV,
			wantComma:  '\t',
		},
		{
			name:     "content sniff extensionless CSV",
			filename: "events.log",
			lines: []string{
				"timestamp,level,service,message",
				"2026-12-14T10:00:00Z,INFO,api,started",
				"2026-12-14T10:00:01Z,ERROR,api,failed",
			},
			wantOK:     true,
			wantFormat: FormatCSV,
			wantComma:  ',',
		},
		{
			name:     "content sniff extensionless TSV",
			filename: "audit.txt",
			lines: []string{
				"timestamp\tlevel\tservice\tmessage",
				"2026-12-14T10:00:00Z\tINFO\tapi\tstarted",
			},
			wantOK:     true,
			wantFormat: FormatTSV,
			wantComma:  '\t',
		},
		{
			name:     "rejects JSONL even with .csv-like content",
			filename: "app.jsonl",
			lines: []string{
				`{"timestamp":"2026-12-14T10:00:00Z","a":1,"b":2}`,
				`{"timestamp":"2026-12-14T10:00:01Z","a":3,"b":4}`,
			},
			wantOK: false,
		},
		{
			name:     "rejects RFC5424 syslog",
			filename: "auth.log",
			lines: []string{
				"<38>1 2026-12-14T10:00:00Z host sshd 1 - - msg, with, commas",
				"<38>1 2026-12-14T10:00:01Z host sshd 1 - - msg2, with, commas",
			},
			wantOK: false,
		},
		{
			name:     "rejects access log",
			filename: "access.log",
			lines: []string{
				`192.0.2.1 - - [14/Dec/2026:10:00:00 +0000] "GET /a,b HTTP/1.1" 200 10`,
				`192.0.2.2 - - [14/Dec/2026:10:00:01 +0000] "GET /c,d HTTP/1.1" 200 20`,
			},
			wantOK: false,
		},
		{
			name:     "rejects timestamped text with commas",
			filename: "gateway.log",
			lines: []string{
				"2026-12-14T10:00:00Z INFO ok, a, b",
				"2026-12-14T10:00:01Z INFO ok, c, d",
			},
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fmtGot, commaGot, hdrs, ok := DetectDelimitedFormat(tc.lines, tc.filename)
			if ok != tc.wantOK {
				t.Fatalf("DetectDelimitedFormat ok = %v, want %v (fmt=%q hdrs=%v)", ok, tc.wantOK, fmtGot, hdrs)
			}
			if !tc.wantOK {
				return
			}
			if fmtGot != tc.wantFormat || commaGot != tc.wantComma {
				t.Errorf("got format=%q comma=%q, want %q %q", fmtGot, commaGot, tc.wantFormat, tc.wantComma)
			}
		})
	}
}
