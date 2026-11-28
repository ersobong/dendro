package parser

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestTimestampDetector_ParseValue_Table(t *testing.T) {
	ref := time.Date(2026, 11, 27, 19, 0, 0, 0, time.UTC)

	tests := []struct {
		name       string
		ref        time.Time
		input      any
		wantOK     bool
		wantLayout string
		wantTime   time.Time
	}{
		{
			name:       "rfc3339 Z with millis",
			ref:        ref,
			input:      "2026-11-27T18:58:37.123Z",
			wantOK:     true,
			wantLayout: "rfc3339",
			wantTime:   time.Date(2026, 11, 27, 18, 58, 37, 123000000, time.UTC),
		},
		{
			name:       "rfc3339 colon-less offset",
			ref:        ref,
			input:      "2026-11-27T18:58:37-0500",
			wantOK:     true,
			wantLayout: "rfc3339",
			wantTime:   time.Date(2026, 11, 27, 23, 58, 37, 0, time.UTC),
		},
		{
			name:       "rfc3339 +02:00 offset",
			ref:        ref,
			input:      "2026-11-27T18:58:37+02:00",
			wantOK:     true,
			wantLayout: "rfc3339",
			wantTime:   time.Date(2026, 11, 27, 16, 58, 37, 0, time.UTC),
		},
		{
			name:       "rfc3339 timezone-less",
			ref:        ref,
			input:      "2026-11-27T18:58:37",
			wantOK:     true,
			wantLayout: "rfc3339",
			wantTime:   time.Date(2026, 11, 27, 18, 58, 37, 0, time.UTC),
		},
		{
			name:       "iso8601 space with comma millis",
			ref:        ref,
			input:      "2026-11-27 18:58:37,123",
			wantOK:     true,
			wantLayout: "iso8601_space",
			wantTime:   time.Date(2026, 11, 27, 18, 58, 37, 123000000, time.UTC),
		},
		{
			name:       "iso8601 space with spaced -05:00",
			ref:        ref,
			input:      "2026-11-27 18:58:37 -05:00",
			wantOK:     true,
			wantLayout: "iso8601_space",
			wantTime:   time.Date(2026, 11, 27, 23, 58, 37, 0, time.UTC),
		},
		{
			name:       "iso8601 space with Z",
			ref:        ref,
			input:      "2026-11-27 18:58:37 Z",
			wantOK:     true,
			wantLayout: "iso8601_space",
			wantTime:   time.Date(2026, 11, 27, 18, 58, 37, 0, time.UTC),
		},
		{
			name:       "iso8601 space with compact -0500",
			ref:        ref,
			input:      "2026-11-27 18:58:37-0500",
			wantOK:     true,
			wantLayout: "iso8601_space",
			wantTime:   time.Date(2026, 11, 27, 23, 58, 37, 0, time.UTC),
		},
		{
			name:       "slash datetime",
			ref:        ref,
			input:      "2026/11/27 18:58:37",
			wantOK:     true,
			wantLayout: "slash_datetime",
			wantTime:   time.Date(2026, 11, 27, 18, 58, 37, 0, time.UTC),
		},
		{
			name:       "apache clf",
			ref:        ref,
			input:      "27/Nov/2026:18:58:37 -0500",
			wantOK:     true,
			wantLayout: "apache_clf",
			wantTime:   time.Date(2026, 11, 27, 23, 58, 37, 0, time.UTC),
		},
		{
			name:       "rfc1123z",
			ref:        ref,
			input:      "Mon, 02 Jan 2006 15:04:05 -0700",
			wantOK:     true,
			wantLayout: "rfc1123z",
			wantTime:   time.Date(2006, 1, 2, 22, 4, 5, 0, time.UTC),
		},
		{
			name:       "rfc1123 GMT",
			ref:        ref,
			input:      "Mon, 2 Jan 2006 15:04:05 GMT",
			wantOK:     true,
			wantLayout: "rfc1123z",
			wantTime:   time.Date(2006, 1, 2, 15, 4, 5, 0, time.UTC),
		},
		{
			name:       "rfc3164 standard",
			ref:        ref,
			input:      "Nov 27 18:58:37",
			wantOK:     true,
			wantLayout: "rfc3164",
			wantTime:   time.Date(2026, 11, 27, 18, 58, 37, 0, time.UTC),
		},
		{
			name:       "rfc3164 single-digit space-padded day",
			ref:        ref,
			input:      "Nov  7 08:01:02",
			wantOK:     true,
			wantLayout: "rfc3164",
			wantTime:   time.Date(2026, 11, 7, 8, 1, 2, 0, time.UTC),
		},
		{
			name:       "rfc3164 Dec->Jan rollover (ref Jan 2026, log Dec)",
			ref:        time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC),
			input:      "Dec 30 23:59:59",
			wantOK:     true,
			wantLayout: "rfc3164",
			wantTime:   time.Date(2025, 12, 30, 23, 59, 59, 0, time.UTC),
		},
		{
			name:       "rfc3164 Jan->Dec positive rollover (ref Dec 31, log Jan 1)",
			ref:        time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC),
			input:      "Jan  1 00:05:00",
			wantOK:     true,
			wantLayout: "rfc3164",
			wantTime:   time.Date(2027, 1, 1, 0, 5, 0, 0, time.UTC),
		},
		{
			name:       "rfc3164 Feb 29 leap year preserved when ref in non-leap year",
			ref:        time.Date(2025, 1, 10, 0, 0, 0, 0, time.UTC),
			input:      "Feb 29 12:00:00",
			wantOK:     true,
			wantLayout: "rfc3164",
			wantTime:   time.Date(2024, 2, 29, 12, 0, 0, 0, time.UTC),
		},
		{
			name:       "string epoch seconds",
			ref:        ref,
			input:      "1638230000",
			wantOK:     true,
			wantLayout: "unix_s",
			wantTime:   time.Unix(1638230000, 0).UTC(),
		},
		{
			name:       "string epoch ms",
			ref:        ref,
			input:      "1638230000123",
			wantOK:     true,
			wantLayout: "unix_ms",
			wantTime:   time.Unix(0, 1638230000123*int64(time.Millisecond)).UTC(),
		},
		{
			name:       "string epoch us",
			ref:        ref,
			input:      "1638230000123456",
			wantOK:     true,
			wantLayout: "unix_us",
			wantTime:   time.Unix(0, 1638230000123456*int64(time.Microsecond)).UTC(),
		},
		{
			name:       "string epoch ns exact precision",
			ref:        ref,
			input:      "1638230000123456789",
			wantOK:     true,
			wantLayout: "unix_ns",
			wantTime:   time.Unix(0, 1638230000123456789).UTC(),
		},
		{
			name:       "string fractional epoch exact ns",
			ref:        ref,
			input:      "1638230000.123456789",
			wantOK:     true,
			wantLayout: "unix_s",
			wantTime:   time.Unix(1638230000, 123456789).UTC(),
		},
		{
			name:       "native int64 epoch ns",
			ref:        ref,
			input:      int64(1638230000123456789),
			wantOK:     true,
			wantLayout: "unix_ns",
			wantTime:   time.Unix(0, 1638230000123456789).UTC(),
		},
		{
			name:       "native uint64 epoch s",
			ref:        ref,
			input:      uint64(1638230000),
			wantOK:     true,
			wantLayout: "unix_s",
			wantTime:   time.Unix(1638230000, 0).UTC(),
		},
		{
			name:       "14-digit epoch ms without int64 overflow",
			ref:        ref,
			input:      int64(10000000000000),
			wantOK:     true,
			wantLayout: "unix_ms",
			wantTime:   time.UnixMilli(10000000000000).UTC(),
		},
		{
			name:       "17-digit epoch us without int64 overflow",
			ref:        ref,
			input:      int64(10000000000000000),
			wantOK:     true,
			wantLayout: "unix_us",
			wantTime:   time.UnixMicro(10000000000000000).UTC(),
		},
		{
			name:       "json.Number epoch ms",
			ref:        ref,
			input:      json.Number("1638230000123"),
			wantOK:     true,
			wantLayout: "unix_ms",
			wantTime:   time.Unix(0, 1638230000123*int64(time.Millisecond)).UTC(),
		},
		{
			name:   "9-digit string rejected as epoch",
			ref:    ref,
			input:  "123456789.5",
			wantOK: false,
		},
		{
			name:   "scientific notation rejected",
			ref:    ref,
			input:  "1.63823e+09",
			wantOK: false,
		},
		{
			name:   "unsupported string",
			ref:    ref,
			input:  "not-a-timestamp",
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			det := NewTimestampDetector(tc.ref)
			ts, layout, _, ok := det.ParseValue(tc.input)
			if ok != tc.wantOK {
				t.Fatalf("ParseValue(%v) ok=%v, want %v", tc.input, ok, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			if layout != tc.wantLayout {
				t.Errorf("layout=%q, want %q", layout, tc.wantLayout)
			}
			if ts.Location() != time.UTC {
				t.Errorf("location=%v, want UTC", ts.Location())
			}
			if !ts.Equal(tc.wantTime) {
				t.Errorf("ts=%v, want %v", ts, tc.wantTime)
			}
		})
	}
}

func TestTimestampDetector_ExtractLeadingTimestamp_CacheAndFallback(t *testing.T) {
	ref := time.Date(2026, 11, 27, 19, 0, 0, 0, time.UTC)
	det := NewTimestampDetector(ref)

	// 1. Initial RFC3339 line
	ts, layout, raw, rest, ok := det.ExtractLeadingTimestamp("2026-11-27T18:58:37Z INFO ready")
	if !ok || layout != "rfc3339" || raw != "2026-11-27T18:58:37Z" || rest != "INFO ready" {
		t.Fatalf("unexpected first extract: ok=%v layout=%s raw=%s rest=%q", ok, layout, raw, rest)
	}
	if ts.Location() != time.UTC {
		t.Fatalf("expected UTC location")
	}

	// 2. Cache hit on second RFC3339 line
	_, layout2, _, rest2, ok2 := det.ExtractLeadingTimestamp("2026-11-27T18:58:38Z WARN slow")
	if !ok2 || layout2 != "rfc3339" || rest2 != "WARN slow" {
		t.Fatalf("unexpected cached extract: ok=%v layout=%s rest=%q", ok2, layout2, rest2)
	}

	// 3. Fallback when format switches to slash_datetime
	_, layout3, _, rest3, ok3 := det.ExtractLeadingTimestamp("2026/11/27 18:58:39 switched")
	if !ok3 || layout3 != "slash_datetime" || rest3 != "switched" {
		t.Fatalf("unexpected fallback extract: ok=%v layout=%s rest=%q", ok3, layout3, rest3)
	}

	// 4. Space-separated ISO-8601 must not consume leading 'Z' from prose words like Zookeeper
	_, layout4, raw4, rest4, ok4 := det.ExtractLeadingTimestamp("2026-11-27 18:58:37 Zookeeper started")
	if !ok4 || layout4 != "iso8601_space" || raw4 != "2026-11-27 18:58:37" || rest4 != "Zookeeper started" {
		t.Fatalf("Zookeeper Z-prefix was corrupted: ok=%v layout=%s raw=%q rest=%q", ok4, layout4, raw4, rest4)
	}
}

func TestNormalizeSeverityAndPRI(t *testing.T) {
	cases := map[string]Severity{
		"trace": SeverityTrace,
		"trc":   SeverityTrace,
		"debug": SeverityDebug,
		"dbg":   SeverityDebug,
		"info":  SeverityInfo,
		"inf":   SeverityInfo,
		"warn":  SeverityWarn,
		"wrn":   SeverityWarn,
		"error": SeverityError,
		"err":   SeverityError,
		"fatal": SeverityFatal,
		"crit":  SeverityFatal,
		"panic": SeverityFatal,
		"other": SeverityUnknown,
	}
	for in, want := range cases {
		if got := NormalizeSeverity(in); got != want {
			t.Errorf("NormalizeSeverity(%q) = %s, want %s", in, got, want)
		}
	}

	if _, sev := SeverityFromSyslogPRI(165); sev != SeverityInfo {
		t.Errorf("expected PRI 165 -> INFO, got %s", sev)
	}
	if _, sev := SeverityFromSyslogPRI(999); sev != SeverityUnknown {
		t.Errorf("expected out-of-range PRI 999 -> UNKNOWN, got %s", sev)
	}
	if _, sev := SeverityFromSyslogPRI(-1); sev != SeverityUnknown {
		t.Errorf("expected negative PRI -> UNKNOWN, got %s", sev)
	}
}

func TestParseJSONL_Comprehensive(t *testing.T) {
	det := NewTimestampDetector(time.Now())

	// Nested flattening, numeric PID, numeric HTTP status preserved, depth limit > 5
	line := `{"@timestamp":"2026-11-27T18:58:37Z","lvl":"warn","hostname":"api-1","service.name":"gateway","pid":4120,"msg":"slow upstream","http":{"request":{"method":"GET"},"status_code":502},"status":502,"tags":[1,2],"deep":{"a":{"b":{"c":{"d":{"e":{"f":99}}}}}}}`
	pr, ok := ParseJSONL(line, det)
	if !ok {
		t.Fatalf("ParseJSONL failed")
	}
	if pr.Format != FormatJSONL || pr.Severity != SeverityWarn || pr.Host != "api-1" || pr.Service != "gateway" || pr.PID != "4120" || pr.Message != "slow upstream" {
		t.Fatalf("unexpected canonical fields: %+v", pr)
	}
	if pr.Fields["http.status_code"] != int64(502) || pr.Fields["status"] != int64(502) {
		t.Fatalf("expected int64 502 in fields, got %v / %v", pr.Fields["http.status_code"], pr.Fields["status"])
	}
	if tags, ok := pr.Fields["tags"].([]any); !ok || tags[0] != int64(1) {
		t.Fatalf("expected converted int64 in slice, got %#v", pr.Fields["tags"])
	}

	// Deterministic tie-breaking: "level" wins over "status", "timestamp" wins over "ts"
	for i := 0; i < 20; i++ {
		tieLine := `{"ts":"2020-01-01T00:00:00Z","timestamp":"2026-11-27T18:58:37Z","status":"info","level":"error","msg":"hi"}`
		tiePR, ok := ParseJSONL(tieLine, nil)
		if !ok {
			t.Fatalf("ParseJSONL with nil detector failed")
		}
		if tiePR.Severity != SeverityError || tiePR.Timestamp.Year() != 2026 {
			t.Fatalf("non-deterministic tie-break on iter %d: %+v", i, tiePR)
		}
	}

	// Reject trailing garbage, concatenated objects, and non-object JSON
	for _, invalid := range []string{
		`{"msg":"ok"} trailing`,
		`{"a":1}{"b":2}`,
		`[1,2,3]`,
		`"just a string"`,
		`null`,
	} {
		if _, ok := ParseJSONL(invalid, det); ok {
			t.Errorf("expected ParseJSONL to reject %q", invalid)
		}
	}

	// >80KB line
	longLine := `{"msg":"` + strings.Repeat("x", 90*1024) + `","level":"info"}`
	prLong, ok := ParseJSONL(longLine, det)
	if !ok || len(prLong.Message) != 90*1024 {
		t.Fatalf("expected 90KB message, ok=%v len=%d", ok, len(prLong.Message))
	}

	// EnsureFields
	var empty ParsedRecord
	empty.EnsureFields()
	if empty.Fields == nil {
		t.Fatalf("EnsureFields did not initialize map")
	}
}

func TestParseSyslogOrText_Table(t *testing.T) {
	ref := time.Date(2026, 11, 27, 19, 0, 0, 0, time.UTC)

	t.Run("RFC5424 with escaped SD brackets and nil dashes", func(t *testing.T) {
		p := NewParser(ref)
		line := `<165>1 2026-11-27T18:58:37.000Z gw01 edge-proxy 4120 - [meta note="bracket \] ok" trace_id="abc-123"] [extra k="v"] Upstream timeout upstream=10.0.0.5`
		pr := p.ParseLine(line)
		if pr.Format != FormatSyslog5424 || pr.Severity != SeverityInfo || pr.Host != "gw01" || pr.Service != "edge-proxy" || pr.PID != "4120" {
			t.Fatalf("unexpected RFC5424 record: %+v", pr)
		}
		if pr.Fields["sd.meta.note"] != `bracket ] ok` {
			t.Errorf("expected unescaped SD note, got %q", pr.Fields["sd.meta.note"])
		}
		if pr.Fields["sd.extra.k"] != "v" || pr.Fields["upstream"] != "10.0.0.5" {
			t.Errorf("unexpected fields: %+v", pr.Fields)
		}
	})

	t.Run("RFC3164 hostless and without PRI", func(t *testing.T) {
		p := NewParser(ref)
		line := `Nov 27 18:58:37 sshd[912]: Failed password for alice`
		pr := p.ParseLine(line)
		if pr.Format != FormatSyslog3164 || pr.Host != "" || pr.Service != "sshd" || pr.PID != "912" || pr.Severity != SeverityError {
			t.Fatalf("unexpected hostless RFC3164 record: %+v", pr)
		}
	})

	t.Run("Generic text with port/URL logfmt and non-severity trace_id", func(t *testing.T) {
		p := NewParser(ref)
		line := `2026-11-27T18:58:37Z addr=10.0.0.1:8080 trace_id=xyz error_count=0 reason="bad \"quote\""`
		pr := p.ParseLine(line)
		if pr.Format != FormatText || pr.Service != "" {
			t.Fatalf("expected FormatText with empty Service, got format=%s svc=%q", pr.Format, pr.Service)
		}
		if pr.Severity != SeverityUnknown {
			t.Errorf("expected SeverityUnknown (not false-positive ERROR/TRACE), got %s", pr.Severity)
		}
		if pr.Fields["addr"] != "10.0.0.1:8080" || pr.Fields["reason"] != `bad "quote"` {
			t.Errorf("unexpected logfmt fields: %+v", pr.Fields)
		}
	})

	t.Run("Generic text bare host:port, URLs, [LEVEL] service, and explicit logfmt level", func(t *testing.T) {
		p := NewParser(ref)

		prHost := p.ParseLine(`2026-11-27T18:58:37Z INFO 10.0.0.1:8080 connection refused`)
		if prHost.Service != "" || prHost.Severity != SeverityInfo || prHost.Message != "10.0.0.1:8080 connection refused" {
			t.Fatalf("bare host:port corrupted service/message: %+v", prHost)
		}

		prURL := p.ParseLine(`2026-11-27T18:58:37Z INFO https://api.example.com/health failed`)
		if prURL.Service != "" || prURL.Severity != SeverityInfo || prURL.Message != "https://api.example.com/health failed" {
			t.Fatalf("URL corrupted service/message: %+v", prURL)
		}

		prSvc := p.ParseLine(`2026-11-27T18:58:37Z [WARN] auth-service: login failed user=alice`)
		if prSvc.Severity != SeverityWarn || prSvc.Service != "auth-service" || prSvc.Fields["user"] != "alice" {
			t.Fatalf("unexpected [WARN] service parse: %+v", prSvc)
		}

		prLevel := p.ParseLine(`2026-11-27T18:58:37Z level=warn msg="health check failed"`)
		if prLevel.Severity != SeverityWarn {
			t.Fatalf("expected explicit logfmt level=warn to win over message keyword, got %s", prLevel.Severity)
		}

		prBadPRI := p.ParseLine(`<999>1 2026-11-27T18:58:37Z gw01 app 1 - - hello`)
		if prBadPRI.Format != FormatSyslog5424 || prBadPRI.Severity != SeverityUnknown {
			t.Fatalf("expected out-of-range PRI to yield SeverityUnknown, got %+v", prBadPRI)
		}
	})

	t.Run("Multiline continuation and malformed JSON fallback", func(t *testing.T) {
		p := NewParser(ref)
		if pr := p.ParseLine("    at com.example.App.main(App.java:42)"); !pr.IsContinuation {
			t.Errorf("expected continuation")
		}
		if pr := p.ParseLine("{invalid json"); !pr.IsContinuation {
			t.Errorf("expected continuation for malformed JSON")
		}
		if pr := ParseSyslogOrText("[WARN]: tag-like line", nil); !pr.IsContinuation {
			t.Errorf("expected continuation for non-timestamped line with nil detector")
		}
	})
}
