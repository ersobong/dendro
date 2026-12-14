package store

import (
	"testing"
	"time"

	"github.com/ersobong/dendro/internal/parser"
)

func TestOverviewAndQuery(t *testing.T) {
	dir := t.TempDir()
	writeSyslogRFC5424File(t, dir, "syslog/app.log", []string{
		"<34>1 2025-05-01T10:00:00Z host1 app 101 - - msg1",
		"<34>1 2025-05-01T10:01:00Z host1 app 101 - - msg2",
	})
	writeSyslogRFC3164File(t, dir, "syslog/auth.log", []string{
		"May  1 10:00:02 host2 sshd[22]: accepted",
		"May  1 10:01:30 host2 sshd[22]: failed",
	})
	writeJSONLFile(t, dir, "app/data.jsonl", []map[string]interface{}{
		{"timestamp": "2025-05-01T10:00:01Z", "level": "warn", "service": "api", "host": "web1", "env": "prod", "message": "slow query"},
		{"timestamp": "2025-05-01T10:02:00Z", "level": "error", "service": "api", "host": "web1", "env": "staging", "message": "db crash"},
	})

	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	ov := s.Overview()
	if ov.TotalFiles != 3 || ov.TotalLines != 6 {
		t.Fatalf("overview files=%d lines=%d", ov.TotalFiles, ov.TotalLines)
	}
	if ov.FormatCounts[parser.FormatSyslog5424] != 1 || ov.FormatCounts[parser.FormatSyslog3164] != 1 || ov.FormatCounts[parser.FormatJSONL] != 1 {
		t.Errorf("FormatCounts: %+v", ov.FormatCounts)
	}
	if qr, err := s.Query(QueryFilter{Severities: []parser.Severity{"error", "warning"}}); err != nil || qr.TotalMatches != 3 {
		t.Errorf("sev query total=%d err=%v", qr.TotalMatches, err)
	}
	t0, _ := time.Parse(time.RFC3339, "2025-05-01T10:00:00Z")
	t1, _ := time.Parse(time.RFC3339, "2025-05-01T10:01:00Z")
	if qr, err := s.Query(QueryFilter{StartTime: t0, EndTime: t1}); err != nil || qr.TotalMatches != 3 {
		t.Errorf("time query total=%d err=%v", qr.TotalMatches, err)
	}
	if qr, err := s.Query(QueryFilter{FilePattern: "*.jsonl"}); err != nil || qr.TotalMatches != 2 {
		t.Errorf("glob query total=%d err=%v", qr.TotalMatches, err)
	}
	if qr, err := s.Query(QueryFilter{FilePattern: "auth"}); err != nil || qr.TotalMatches != 2 {
		t.Errorf("substr file query total=%d err=%v", qr.TotalMatches, err)
	}
	if qr, err := s.Query(QueryFilter{FieldEquals: map[string]string{"service": "api", "env": "prod", "level": "warn"}, FieldContains: map[string]string{"message": "QUERY"}}); err != nil || qr.TotalMatches != 1 {
		t.Errorf("field query total=%d err=%v", qr.TotalMatches, err)
	}
	if qr, err := s.Query(QueryFilter{QuerySubstring: "CRASH", Regex: `db[[:space:]]+crash`}); err != nil || qr.TotalMatches != 1 {
		t.Errorf("regex query total=%d err=%v", qr.TotalMatches, err)
	}
	if _, err := s.Query(QueryFilter{Regex: "[bad"}); err == nil {
		t.Errorf("expected invalid regex error")
	}
	if qr, err := s.Query(QueryFilter{Limit: 1, Offset: 1}); err != nil || len(qr.Records) != 1 || qr.TotalMatches != 6 {
		t.Errorf("page query len=%d total=%d err=%v", len(qr.Records), qr.TotalMatches, err)
	}
}

func TestAggregate(t *testing.T) {
	dir := t.TempDir()
	writeSyslogRFC5424File(t, dir, "syslog/app.log", []string{"<34>1 2025-05-01T10:00:00Z host1 app 101 - - msg1"})
	writeJSONLFile(t, dir, "app/data.jsonl", []map[string]interface{}{
		{"timestamp": "2025-05-01T10:00:10Z", "level": "error", "service": "api", "host": "web1", "env": "prod", "message": "m1"},
		{"timestamp": "2025-05-01T10:01:10Z", "level": "error", "service": "api", "host": "web1", "env": "dev", "message": "m2"},
		{"timestamp": "2025-05-02T10:00:10Z", "level": "warn", "service": "worker", "host": "web2", "env": "prod", "message": "m3"},
	})

	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	for _, gb := range []string{"severity", "file", "service", "host", "field:env"} {
		if res, err := s.Aggregate(AggregateRequest{GroupBy: gb}); err != nil || res.TotalMatched != 4 || len(res.Buckets) == 0 {
			t.Errorf("GroupBy %s: total=%d buckets=%v err=%v", gb, res.TotalMatched, res.Buckets, err)
		}
	}
	if res, err := s.Aggregate(AggregateRequest{GroupBy: "service", TopN: 1}); err != nil || len(res.Buckets) != 1 || res.Buckets[0].Key != "api" || res.Buckets[0].Count != 2 {
		t.Errorf("TopN: %+v err=%v", res, err)
	}
	if res, err := s.Aggregate(AggregateRequest{GroupBy: "time_bucket", BucketSize: "1m"}); err != nil || len(res.Buckets) != 3 || res.Buckets[0].Key > res.Buckets[1].Key {
		t.Errorf("1m bucket: %+v err=%v", res, err)
	}
	if res, err := s.Aggregate(AggregateRequest{GroupBy: "time_bucket", BucketSize: "1d"}); err != nil || len(res.Buckets) != 2 {
		t.Errorf("1d bucket: %+v err=%v", res, err)
	}
	if _, err := s.Aggregate(AggregateRequest{GroupBy: "bad"}); err == nil {
		t.Errorf("expected invalid GroupBy error")
	}
	if _, err := s.Aggregate(AggregateRequest{GroupBy: "time_bucket", BucketSize: "0m"}); err == nil {
		t.Errorf("expected zero BucketSize error")
	}
}

func TestGetContext(t *testing.T) {
	dir := t.TempDir()
	writeJSONLFile(t, dir, "app/data.jsonl", []map[string]interface{}{
		{"timestamp": "2025-05-01T10:00:01Z", "level": "info", "message": "j1"},
		{"timestamp": "2025-05-01T10:00:05Z", "level": "error", "message": "j2"},
		{"timestamp": "2025-05-01T10:00:20Z", "level": "info", "message": "j3"},
	})
	writeSyslogRFC5424File(t, dir, "syslog/app.log", []string{
		"<34>1 2025-05-01T10:00:00Z host1 app 101 - - s1",
		"<34>1 2025-05-01T10:00:02Z host1 app 101 - - s2",
	})

	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	if ctx, err := s.GetContext(ContextRequest{File: "app/data.jsonl", LineNum: 2, Before: 1, After: 1}); err != nil || ctx.Target == nil || ctx.Target.LineNum != 2 || len(ctx.Records) != 3 {
		t.Fatalf("line ctx: target=%v len=%d err=%v", ctx.Target, len(ctx.Records), err)
	}
	ctxW, err := s.GetContext(ContextRequest{File: "app/data.jsonl", LineNum: 1, Window: 2 * time.Second})
	if err != nil || len(ctxW.Records) != 3 {
		t.Fatalf("window ctx len=%d err=%v", len(ctxW.Records), err)
	}
	for i := 1; i < len(ctxW.Records); i++ {
		if ctxW.Records[i].Record.Timestamp.Before(ctxW.Records[i-1].Record.Timestamp) {
			t.Errorf("window ctx not chronological")
		}
	}
}
func TestGetContextEdgeCasesAndAmbiguity(t *testing.T) {
	dir := t.TempDir()
	writeSyslogRFC5424File(t, dir, "a/app.log", []string{
		"2025-05-01T10:00:00Z INFO a1",
	})
	writeSyslogRFC5424File(t, dir, "b/app.log", []string{
		"2025-05-01T10:00:01Z INFO b1",
	})

	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	// Empty file with LineNum > 0 should error
	if _, err := s.GetContext(ContextRequest{LineNum: 1}); err == nil {
		t.Errorf("expected error for empty file with LineNum > 0")
	}

	// Negative Window
	if _, err := s.GetContext(ContextRequest{File: "a/app.log", LineNum: 1, Window: -time.Second}); err == nil {
		t.Errorf("expected error for negative Window")
	}

	// Negative Before
	if _, err := s.GetContext(ContextRequest{File: "a/app.log", LineNum: 1, Before: -1}); err == nil {
		t.Errorf("expected error for negative Before")
	}

	// Negative After
	if _, err := s.GetContext(ContextRequest{File: "a/app.log", LineNum: 1, After: -1}); err == nil {
		t.Errorf("expected error for negative After")
	}

	// Ambiguous basename
	if _, err := s.GetContext(ContextRequest{File: "app.log", LineNum: 1}); err == nil {
		t.Errorf("expected error for ambiguous basename")
	}

	// Valid request
	ctx, err := s.GetContext(ContextRequest{File: "a/app.log", LineNum: 1})
	if err != nil {
		t.Fatalf("GetContext failed: %v", err)
	}
	if ctx.Target == nil || ctx.Target.RelPath != "a/app.log" {
		t.Fatalf("unexpected target: %+v", ctx.Target)
	}
}

func TestAggregateCamelCaseNullAndSeverityNormalize(t *testing.T) {
	dir := t.TempDir()
	writeJSONLFile(t, dir, "app.jsonl", []map[string]interface{}{
		{"timestamp": "2025-05-01T10:00:00Z", "level": "warn", "camelCaseKey": "alpha", "message": "m1"},
		{"timestamp": "2025-05-01T10:00:01Z", "level": "warn", "camelCaseKey": nil, "message": "m2"},
		{"timestamp": "2025-05-01T10:00:02Z", "level": "error", "message": "m3"},
	})

	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	// Aggregate by camelCaseKey
	for _, groupBy := range []string{"field:camelCaseKey", "FIELD:camelCaseKey"} {
		res, err := s.Aggregate(AggregateRequest{GroupBy: groupBy})
		if err != nil {
			t.Fatalf("Aggregate %s failed: %v", groupBy, err)
		}
		if res.TotalMatched != 3 {
			t.Fatalf("Aggregate %s total matched expected 3 got %d", groupBy, res.TotalMatched)
		}
		var alphaCount, unknownCount int
		for _, b := range res.Buckets {
			switch b.Key {
			case "alpha":
				alphaCount = b.Count
			case "(unknown)":
				unknownCount = b.Count
			case "<nil>":
				t.Fatalf("unexpected bucket key <nil>")
			}
		}
		if alphaCount != 1 || unknownCount != 2 {
			t.Fatalf("Aggregate %s bucket counts expected alpha=1 unknown=2 got alpha=%d unknown=%d", groupBy, alphaCount, unknownCount)
		}
	}

	// Query severity normalization: warning -> warn
	qr, err := s.Query(QueryFilter{FieldEquals: map[string]string{"level": "warning"}})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if qr.TotalMatches != 2 {
		t.Fatalf("Query severity normalization expected 2 matches got %d", qr.TotalMatches)
	}
}
func TestQueryDirectoryGlobPattern(t *testing.T) {
	dir := t.TempDir()
	writeTextFile(t, dir, "sub/app.log", []string{"2025-05-01T10:00:00Z INFO sub1"})
	writeTextFile(t, dir, "other/app.log", []string{"2025-05-01T10:00:01Z INFO other1"})
	writeTextFile(t, dir, "sub/notes.txt", []string{"2025-05-01T10:00:02Z INFO note1"})

	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	qr, err := s.Query(QueryFilter{FilePattern: "sub/*.log"})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if qr.TotalMatches != 1 || qr.Records[0].RelPath != "sub/app.log" {
		t.Fatalf("Expected 1 match sub/app.log got %d %v", qr.TotalMatches, qr.Records)
	}

	qr, err = s.Query(QueryFilter{FilePattern: "*/*.log"})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if qr.TotalMatches != 2 {
		t.Fatalf("Expected 2 matches for */*.log got %d", qr.TotalMatches)
	}
}
func TestAggregateBucketSizeIgnoredForNonTimeBucket(t *testing.T) {
	dir := t.TempDir()
	writeJSONLFile(t, dir, "app.jsonl", []map[string]interface{}{
		{"severity": "info", "timestamp": "2025-05-01T10:00:00Z"},
		{"severity": "error", "timestamp": "2025-05-01T10:00:00Z"},
	})

	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	res, err := s.Aggregate(AggregateRequest{GroupBy: "severity", BucketSize: "invalid"})
	if err != nil {
		t.Fatalf("Aggregate severity invalid bucket: %v", err)
	}
	if res.TotalMatched != 2 {
		t.Fatalf("Expected 2 matched severity aggregate got %d", res.TotalMatched)
	}

	_, err = s.Aggregate(AggregateRequest{GroupBy: "time_bucket", BucketSize: "invalid"})
	if err == nil {
		t.Fatalf("Expected error for invalid time_bucket bucket size")
	}
}
