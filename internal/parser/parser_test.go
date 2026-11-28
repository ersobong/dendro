package parser

import (
	"strings"
	"testing"
	"time"
)

// Helper to parse timestamp string using TimestampDetector
func parseTimestamp(t *testing.T, det *TimestampDetector, s string) (time.Time, string, string, bool) {
	t.Helper()
	ts, layout, raw, ok := det.ParseValue(s)
	if !ok {
		t.Fatalf("ParseValue failed for %q", s)
	}
	return ts, layout, raw, ok
}

func TestTimestampDetector_ParseValue(t *testing.T) {
	ref := time.Date(2026, 11, 27, 19, 0, 0, 0, time.UTC)
	det := NewTimestampDetector(ref)

	// RFC3339
	ts, layout, raw, _ := parseTimestamp(t, det, "2026-11-27T18:58:37.123Z")
	if layout != "rfc3339" {
		t.Fatalf("expected layout rfc3339, got %s", layout)
	}
	if raw != "2026-11-27T18:58:37.123Z" {
		t.Fatalf("raw mismatch: %s", raw)
	}
	if !ts.Equal(time.Date(2026, 11, 27, 18, 58, 37, 123000000, time.UTC)) {
		t.Fatalf("timestamp mismatch: %v", ts)
	}

	// RFC1123Z
	ts, layout, raw, _ = parseTimestamp(t, det, "Mon, 02 Jan 2006 15:04:05 -0700")
	if layout != "rfc1123z" {
		t.Fatalf("expected rfc1123z layout, got %s", layout)
	}
	if !ts.Equal(time.Date(2006, 1, 2, 15, 4, 5, 0, time.FixedZone("-0700", -7*3600))) {
		t.Fatalf("timestamp mismatch: %v", ts)
	}

	// Slash date
	ts, layout, raw, _ = parseTimestamp(t, det, "2026/11/27 18:58:37")
	if layout != "slash_datetime" {
		t.Fatalf("expected slash_datetime layout, got %s", layout)
	}
	if !ts.Equal(time.Date(2026, 11, 27, 18, 58, 37, 0, time.UTC)) {
		t.Fatalf("timestamp mismatch: %v", ts)
	}

	// Apache CLF
	ts, layout, raw, _ = parseTimestamp(t, det, "27/Nov/2026:18:58:37 -0500")
	if layout != "apache_clf" {
		t.Fatalf("expected apache_clf layout, got %s", layout)
	}
	if !ts.Equal(time.Date(2026, 11, 27, 18, 58, 37, 0, time.FixedZone("-0500", -5*3600))) {
		t.Fatalf("timestamp mismatch: %v", ts)
	}

	// RFC3164 (with inferred year from refTime)
	ts, layout, raw, _ = parseTimestamp(t, det, "Nov 27 18:58:37")
	if layout != "rfc3164" {
		t.Fatalf("expected rfc3164 layout, got %s", layout)
	}
	if ts.Year() != 2026 {
		t.Fatalf("expected inferred year 2026 for RFC3164, got %d", ts.Year())
	}

	// Numeric epoch seconds
	ts, layout, raw, _ = parseTimestamp(t, det, "1638230000")
	if layout != "unix_s" {
		t.Fatalf("expected unix_s layout, got %s", layout)
	}
	if !ts.Equal(time.Unix(1638230000, 0)) {
		t.Fatalf("timestamp mismatch: %v", ts)
	}

	// Numeric epoch milliseconds
	ts, layout, raw, _ = parseTimestamp(t, det, "1638230000123")
	if layout != "unix_ms" {
		t.Fatalf("expected unix_ms layout, got %s", layout)
	}
	expectedNs := int64(1638230000123) * int64(time.Millisecond)
	if ts.UnixNano() != expectedNs {
		t.Fatalf("expected ns %d, got %d", expectedNs, ts.UnixNano())
	}

	// Numeric epoch microseconds
	ts, layout, raw, _ = parseTimestamp(t, det, "1638230000123456")
	if layout != "unix_us" {
		t.Fatalf("expected unix_us layout, got %s", layout)
	}
	if ts.UnixNano() != 1638230000123456*int64(time.Microsecond) {
		t.Fatalf("expected ns %d, got %d", 1638230000123456*int64(time.Microsecond), ts.UnixNano())
	}

	// Numeric epoch nanoseconds
	ts, layout, raw, _ = parseTimestamp(t, det, "1638230000123456789")
	if layout != "unix_ns" {
		t.Fatalf("expected unix_ns layout, got %s", layout)
	}
	if ts.UnixNano() != 1638230000123456789 {
		t.Fatalf("expected ns 1638230000123456789, got %d", ts.UnixNano())
	}

	// Float seconds
	ts, layout, raw, _ = parseTimestamp(t, det, "1638230000.123")
	if layout != "unix_s" {
		t.Fatalf("expected unix_s layout, got %s", layout)
	}
	if ts.Unix() != 1638230000 {
		t.Fatalf("expected seconds 1638230000, got %d", ts.Unix())
	}

	// Unsupported format should fail
	if _, _, _, ok := det.ParseValue("not-a-timestamp"); ok {
		t.Fatalf("expected failure for unsupported format")
	}
}

func TestTimestampDetector_Cache(t *testing.T) {
	det := NewTimestampDetector(time.Now())
	_, layout1, _, _ := det.ParseValue("2026-11-27T18:58:37Z")
	_, layout2, _, _ := det.ParseValue("2026-11-27T18:58:38Z")
	if layout1 != layout2 || layout1 != "rfc3339" {
		t.Fatalf("expected same rfc3339 layout for repeated parse, got %s and %s", layout1, layout2)
	}
	_, layout3, _, _ := det.ParseValue("2026/11/27 18:58:37")
	if layout3 != "slash_datetime" {
		t.Fatalf("expected slash_datetime layout, got %s", layout3)
	}
	_, layout4, _, _ := det.ParseValue("2026/11/27 18:58:38")
	if layout3 != layout4 {
		t.Fatalf("expected same layout for repeated parse of slash date")
	}
}

func TestNormalizeSeverity(t *testing.T) {
	cases := map[string]Severity{
		"trace":         SeverityTrace,
		"trc":           SeverityTrace,
		"debug":         SeverityDebug,
		"dbg":           SeverityDebug,
		"info":          SeverityInfo,
		"inf":           SeverityInfo,
		"notice":        SeverityInfo,
		"informational": SeverityInfo,
		"warn":          SeverityWarn,
		"warning":       SeverityWarn,
		"warnin":        SeverityWarn,
		"error":         SeverityError,
		"err":           SeverityError,
		"errr":          SeverityError,
		"fatal":         SeverityFatal,
		"crit":          SeverityFatal,
		"critical":      SeverityFatal,
		"alert":         SeverityFatal,
		"emerg":         SeverityFatal,
		"emergency":     SeverityFatal,
		"panic":         SeverityFatal,
		"unknown":       SeverityUnknown,
	}
	for raw, expected := range cases {
		got := NormalizeSeverity(raw)
		if got != expected {
			t.Fatalf("NormalizeSeverity(%q) = %s, want %s", raw, got, expected)
		}
	}
}

func TestSeverityFromSyslogPRI(t *testing.T) {
	tests := []struct {
		pri int
		fac int
		sev Severity
	}{
		{pri: 13, fac: 1, sev: SeverityInfo},
		{pri: 3, fac: 0, sev: SeverityError},
		{pri: 0, fac: 0, sev: SeverityFatal},
		{pri: -1, fac: 0, sev: SeverityUnknown},
	}
	for _, tc := range tests {
		fac, sev := SeverityFromSyslogPRI(tc.pri)
		if fac != tc.fac || sev != tc.sev {
			t.Fatalf("PRI %d: got fac %d, sev %s; want fac %d, sev %s", tc.pri, fac, sev, tc.fac, tc.sev)
		}
	}
}

func TestParseJSONL(t *testing.T) {
	det := NewTimestampDetector(time.Now())
	line := `{"@timestamp":"2026-11-27T18:58:37Z","level":"error","host":"gw01","service":"edge-proxy","pid":4120,"msg":"Upstream timeout","http":{"status_code":500,"request":{"method":"GET"}}}`
	pr, ok := ParseJSONL(line, det)
	if !ok {
		t.Fatalf("ParseJSONL failed for valid JSONL")
	}
	if pr.Format != FormatJSONL {
		t.Fatalf("expected FormatJSONL, got %s", pr.Format)
	}
	if !pr.HasTimestamp || pr.Timestamp.IsZero() {
		t.Fatalf("expected timestamp parsed")
	}
	if pr.Severity != SeverityError {
		t.Fatalf("expected severity ERROR, got %s", pr.Severity)
	}
	if pr.Host != "gw01" {
		t.Fatalf("expected host gw01, got %s", pr.Host)
	}
	if pr.Service != "edge-proxy" {
		t.Fatalf("expected service edge-proxy, got %s", pr.Service)
	}
	if pr.PID != "4120" {
		t.Fatalf("expected pid 4120, got %s", pr.PID)
	}
	if pr.Message != "Upstream timeout" {
		t.Fatalf("expected message, got %s", pr.Message)
	}
	if v, ok := pr.Fields["http.request.method"]; !ok || v != "GET" {
		t.Fatalf("expected http.request.method GET, got %v", v)
	}
	if v, ok := pr.Fields["http.status_code"]; !ok || v != int64(500) {
		t.Fatalf("expected http.status_code 500, got %v (%T)", v, v)
	}
	line2 := `{"status":500}`
	pr2, ok := ParseJSONL(line2, det)
	if !ok {
		t.Fatalf("ParseJSONL failed for status numeric")
	}
	if v, ok := pr2.Fields["status"]; !ok || v != int64(500) {
		t.Fatalf("expected status field 500, got %v (%T)", v, v)
	}
	line3 := `{"status":"error"}`
	pr3, ok := ParseJSONL(line3, det)
	if !ok {
		t.Fatalf("ParseJSONL failed for status string")
	}
	if pr3.Severity != SeverityError {
		t.Fatalf("expected severity ERROR, got %s", pr3.Severity)
	}
	var sb strings.Builder
	sb.WriteString(`{"msg":"`)
	sb.WriteString(strings.Repeat("x", 90*1024))
	sb.WriteString(`","level":"info"}`)
	longLine := sb.String()
	det2 := NewTimestampDetector(time.Now())
	prLong, ok := ParseJSONL(longLine, det2)
	if !ok {
		t.Fatalf("ParseJSONL failed for >80KB line")
	}
	if len(prLong.Message) != 90*1024 {
		t.Fatalf("expected 90KB message, got %d", len(prLong.Message))
	}
}

func TestParser_ParseLine_JSONLFirst(t *testing.T) {
	p := NewParser(time.Now())
	line := `{"@timestamp":"2026-11-27T18:58:37Z","msg":"test"}`
	pr := p.ParseLine(line)
	if pr.Format != FormatJSONL {
		t.Fatalf("expected JSONL format, got %s", pr.Format)
	}
}

func TestParser_ParseLine_SyslogOrText(t *testing.T) {
	p := NewParser(time.Now())
	line := `<165>1 2026-11-27T18:58:37.000Z gw01 edge-proxy 4120 ID47 [meta trace_id="abc-123" region="us-east"] Upstream timeout upstream=10.0.0.5`
	pr := p.ParseLine(line)
	if pr.Format != FormatSyslog5424 {
		t.Fatalf("expected RFC5424 format, got %s", pr.Format)
	}
	if pr.Severity != SeverityInfo {
		t.Fatalf("expected severity INFO, got %s", pr.Severity)
	}
	if pr.Host != "gw01" || pr.Service != "edge-proxy" || pr.PID != "4120" {
		t.Fatalf("unexpected host/service/ pid: %s %s %s", pr.Host, pr.Service, pr.PID)
	}
	if _, ok := pr.Fields["sd.meta.trace_id"]; !ok {
		t.Fatalf("expected structured data field sd.meta.trace_id")
	}
	if _, ok := pr.Fields["upstream"]; !ok {
		t.Fatalf("expected logfmt field upstream")
	}
	line2 := `<38>Nov 27 18:58:37 gw01 edge-proxy[4120]: Upstream timeout`
	pr2 := p.ParseLine(line2)
	if pr2.Format != FormatSyslog3164 {
		t.Fatalf("expected RFC3164 format, got %s", pr2.Format)
	}
	if pr2.Severity != SeverityInfo {
		t.Fatalf("expected severity INFO, got %s", pr2.Severity)
	}
	if pr2.Host != "gw01" || pr2.Service != "edge-proxy" || pr2.PID != "4120" {
		t.Fatalf("unexpected host/service/ pid: %s %s %s", pr2.Host, pr2.Service, pr2.PID)
	}
	line3 := `2026-11-27T18:58:37Z [WARN] auth-service: login failed user=alice`
	pr3 := p.ParseLine(line3)
	if pr3.Format != FormatText {
		t.Fatalf("expected text format, got %s", pr3.Format)
	}
	if pr3.Severity != SeverityWarn {
		t.Fatalf("expected severity WARN, got %s", pr3.Severity)
	}
	if pr3.Service != "auth-service" {
		t.Fatalf("expected service auth-service, got %s", pr3.Service)
	}
	if v, ok := pr3.Fields["user"]; !ok || v != "alice" {
		t.Fatalf("expected field user=alice, got %v", v)
	}
	line4 := `    at com.example.App.main(App.java:42)`
	pr4 := p.ParseLine(line4)
	if !pr4.IsContinuation {
		t.Fatalf("expected continuation line")
	}
	line5 := `{invalid json`
	pr5 := p.ParseLine(line5)
	if !pr5.IsContinuation {
		t.Fatalf("expected continuation for malformed JSON")
	}
}
