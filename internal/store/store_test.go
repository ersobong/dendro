package store

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ersobong/dendro/internal/evtxtest"
	"github.com/ersobong/dendro/internal/parser"
)

// Helper to write a simple text file with given lines.
func writeTextFile(t *testing.T, dir, name string, lines []string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	data := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatalf("failed to write text file %s: %v", path, err)
	}
	return path
}

// Helper to write a JSONL file with given records.
func writeJSONLFile(t *testing.T, dir, name string, records []map[string]interface{}) string {
	t.Helper()
	path := filepath.Join(dir, name)
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	var buf bytes.Buffer
	for _, rec := range records {
		b, err := json.Marshal(rec)
		if err != nil {
			t.Fatalf("failed to marshal record: %v", err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("failed to write JSONL file %s: %v", path, err)
	}
	return path
}

// Helper to write a simple syslog RFC5424 file.
func writeSyslogRFC5424File(t *testing.T, dir, name string, lines []string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	data := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatalf("failed to write syslog RFC5424 file %s: %v", path, err)
	}
	return path
}

// Helper to write a simple syslog RFC3164 file.
func writeSyslogRFC3164File(t *testing.T, dir, name string, lines []string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	data := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatalf("failed to write syslog RFC3164 file %s: %v", path, err)
	}
	return path
}

// Helper to write a binary file containing a NUL byte.
func writeBinaryFile(t *testing.T, dir, name string, content []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("failed to write binary file %s: %v", path, err)
	}
	return path
}

// Helper to write a file with mixed line endings, a long line, and a line without trailing newline.
func writeLineEndingsFile(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	longLine := strings.Repeat("x", 85*1024)
	data := []byte("line1\r\n")
	data = append(data, []byte("line2\n")...)
	data = append(data, []byte(longLine)...)
	data = append(data, []byte("\n")...)
	data = append(data, []byte("lastline")...)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("failed to write line endings file %s: %v", path, err)
	}
	return path
}

// Helper to write a multiline stack trace file.
func writeMultilineFile(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	data := []byte("2025-05-01T10:00:00Z ERROR boom\n\tat pkg.Fn(file.go:10)\n")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("failed to write multiline file %s: %v", path, err)
	}
	return path
}

// Helper to generate a large JSONL file with n lines.
func writeLargeJSONLFile(t *testing.T, dir string, n int) string {
	t.Helper()
	path := filepath.Join(dir, "large.jsonl")
	var buf bytes.Buffer
	baseTime := time.Date(2025, 5, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		rec := map[string]interface{}{
			"timestamp": baseTime.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano),
			"severity":  "info",
			"service":   fmt.Sprintf("svc%d", i%10),
			"host":      fmt.Sprintf("host%d", i%5),
			"level":     "info",
			"message":   fmt.Sprintf("ok %d", i),
		}
		if i%10000 == 0 {
			rec["severity"] = "error"
			rec["level"] = "error"
			rec["message"] = "needle fail"
		}
		b, err := json.Marshal(rec)
		if err != nil {
			t.Fatalf("marshal error: %v", err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("failed to write large JSONL file: %v", err)
	}
	return path
}

// TestOpenSingleFileAndBinaryRejection tests opening single text/JSONL files and binary rejection.
func TestOpenSingleFileAndBinaryRejection(t *testing.T) {
	dir := t.TempDir()
	// Text file
	txtPath := writeTextFile(t, dir, "sample.txt", []string{"line1", "line2"})
	s, err := Open(txtPath)
	if err != nil {
		t.Fatalf("Open failed for text file: %v", err)
	}
	defer s.Close()
	files := s.Files()
	if len(files) != 1 {
		t.Fatalf("expected 1 file, got %d", len(files))
	}
	f := files[0]
	if f.RelPath != filepath.Base(txtPath) {
		t.Errorf("RelPath expected %s, got %s", filepath.Base(txtPath), f.RelPath)
	}
	if f.LineCount != 2 {
		t.Errorf("LineCount expected 2, got %d", f.LineCount)
	}
	entries := s.Entries()
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}
	raw, err := s.ReadRawLine(entries[0])
	if err != nil {
		t.Fatalf("ReadRawLine error: %v", err)
	}
	if raw != "line1" {
		t.Errorf("ReadRawLine expected 'line1', got %q", raw)
	}
	rec, err := s.ReadRecord(entries[0])
	if err != nil {
		t.Fatalf("ReadRecord error: %v", err)
	}
	if rec.Record.Format != parser.FormatText {
		t.Errorf("expected format Text, got %s", rec.Record.Format)
	}
	// JSONL file
	jsonPath := writeJSONLFile(t, dir, "sample.jsonl", []map[string]interface{}{{"timestamp": time.Now().Format(time.RFC3339Nano), "severity": "info", "service": "svc", "host": "host", "level": "info", "message": "msg"}})
	s2, err := Open(jsonPath)
	if err != nil {
		t.Fatalf("Open failed for JSONL file: %v", err)
	}
	defer s2.Close()
	entries2 := s2.Entries()
	if len(entries2) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(entries2))
	}
	rec2, err := s2.ReadRecord(entries2[0])
	if err != nil {
		t.Fatalf("ReadRecord error: %v", err)
	}
	if rec2.Record.Format != parser.FormatJSONL {
		t.Errorf("unexpected record format: %s", rec2.Record.Format)
	}
	// Binary file
	binPath := writeBinaryFile(t, dir, "binary.bin", []byte{0x00, 0x01, 0x02})
	_, err = Open(binPath)
	if err == nil {
		t.Errorf("expected error opening binary file, got nil")
	}
}

// TestOpenDirectoryFiltering tests directory filtering logic.
func TestOpenDirectoryFiltering(t *testing.T) {
	dir := t.TempDir()
	writeSyslogRFC3164File(t, dir, "syslog/auth.log", []string{"Oct 11 22:14:15 myhost app: auth success"})
	writeJSONLFile(t, dir, "app/service.jsonl", []map[string]interface{}{{"timestamp": time.Now().Format(time.RFC3339Nano), "severity": "debug", "service": "svc", "host": "host", "level": "debug", "message": "msg"}})
	writeTextFile(t, dir, ".git/config", []string{"[core]"})
	writeTextFile(t, dir, ".hidden.log", []string{"hidden"})
	writeTextFile(t, dir, "archive.log.gz", []string{"gzipped"})
	writeBinaryFile(t, dir, "dump.bin", []byte{0x00, 0x01})
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer s.Close()
	files := s.Files()
	if len(files) != 2 {
		t.Fatalf("expected 2 indexed files, got %d", len(files))
	}
	expected := []string{"app/service.jsonl", "syslog/auth.log"}
	for i, f := range files {
		if f.RelPath != expected[i] {
			t.Errorf("expected file %s at index %d, got %s", expected[i], i, f.RelPath)
		}
	}
}

// TestLineEndingsLongLinesAndContinuations tests line ending handling and multiline stack traces.
func TestLineEndingsLongLinesAndContinuations(t *testing.T) {
	dir := t.TempDir()
	// Line endings file
	lePath := writeLineEndingsFile(t, dir, "lines.txt")
	s, err := Open(lePath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer s.Close()
	entries := s.Entries()
	if len(entries) != 4 {
		t.Fatalf("expected 4 entries, got %d", len(entries))
	}
	for i, e := range entries {
		raw, err := s.ReadRawLine(e)
		if err != nil {
			t.Fatalf("ReadRawLine error: %v", err)
		}
		if len(raw) != int(e.ByteLen) {
			t.Errorf("entry %d: ByteLen %d does not match actual %d", i, e.ByteLen, len(raw))
		}
	}
	// Multiline stack trace
	mtPath := writeMultilineFile(t, dir, "stack.txt")
	s2, err := Open(mtPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer s2.Close()
	entries2 := s2.Entries()
	if len(entries2) != 2 {
		t.Fatalf("expected 2 entries for stack trace, got %d", len(entries2))
	}
	if !entries2[1].IsContinuation {
		t.Errorf("second entry should be continuation")
	}
	if entries2[1].TimestampNano != entries2[0].TimestampNano {
		t.Errorf("continuation timestamp mismatch")
	}
	if entries2[1].Severity != parser.SeverityError {
		t.Errorf("continuation severity mismatch")
	}
	// Query for error severity within time window
	start, _ := time.Parse(time.RFC3339, "2025-05-01T10:00:00Z")
	end, _ := time.Parse(time.RFC3339, "2025-05-01T10:02:00Z")
	qf := QueryFilter{Severities: []parser.Severity{parser.SeverityError}, StartTime: start, EndTime: end}
	qr, err := s2.Query(qf)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if len(qr.Records) != 2 {
		t.Errorf("expected 2 matches for error severity, got %d", len(qr.Records))
	}
}

// TestLargeFileScale100K tests large file handling.
func TestLargeFileScale100K(t *testing.T) {
	dir := t.TempDir()
	path := writeLargeJSONLFile(t, dir, 100000)
	s, err := Open(path, StoreOptions{MaxSamples: 500})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer s.Close()
	if len(s.Entries()) != 100000 {
		t.Errorf("expected 100000 entries, got %d", len(s.Entries()))
	}
	if len(s.Samples()) != 500 {
		t.Errorf("expected 500 samples, got %d", len(s.Samples()))
	}
	ov := s.Overview()
	if ov.TotalLines != 100000 {
		t.Errorf("expected TotalLines 100000, got %d", ov.TotalLines)
	}
	// Query for error severity with needle substring
	start, _ := time.Parse(time.RFC3339, "2025-01-01T00:00:00Z")
	end, _ := time.Parse(time.RFC3339, "2025-12-31T23:59:59Z")
	qf := QueryFilter{StartTime: start, EndTime: end, Severities: []parser.Severity{parser.SeverityError}, QuerySubstring: "needle"}
	t0 := time.Now()
	qr, err := s.Query(qf)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if qr.TotalMatches != 10 {
		t.Errorf("expected 10 matches, got %d", qr.TotalMatches)
	}
	if time.Since(t0) > 5*time.Second {
		t.Errorf("query took longer than 5s")
	}
}
func TestReservoirSamplingNoTrailingNewlineMultiFile(t *testing.T) {
	dir := t.TempDir()
	// create 3 files with no trailing newline
	for i, name := range []string{"f1.txt", "f2.txt", "f3.txt"} {
		path := filepath.Join(dir, name)
		data := []byte(fmt.Sprintf("line%d", i+1))
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatalf("failed to write %s: %v", path, err)
		}
	}
	s, err := Open(dir, StoreOptions{MaxSamples: 2})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer s.Close()
	if len(s.Entries()) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(s.Entries()))
	}
	if len(s.Samples()) != 2 {
		t.Fatalf("expected 2 samples, got %d", len(s.Samples()))
	}
}

func TestClosedStoreErrors(t *testing.T) {
	dir := t.TempDir()
	path := writeJSONLFile(t, dir, "sample.jsonl", []map[string]interface{}{{"timestamp": time.Now().Format(time.RFC3339Nano), "severity": "info", "service": "svc", "host": "host", "level": "info", "message": "msg"}})
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	entry := s.Entries()[0]
	rel := s.Files()[0].RelPath
	if err := s.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if _, err := s.ReadRawLine(entry); err == nil {
		t.Errorf("expected error from ReadRawLine after close")
	}
	if _, err := s.ReadRecord(entry); err == nil {
		t.Errorf("expected error from ReadRecord after close")
	}
	if _, err := s.Query(QueryFilter{}); err == nil {
		t.Errorf("expected error from Query after close")
	}
	if _, err := s.Aggregate(AggregateRequest{GroupBy: "severity"}); err == nil {
		t.Errorf("expected error from Aggregate after close")
	}
	if _, err := s.GetContext(ContextRequest{File: rel, LineNum: 1}); err == nil {
		t.Errorf("expected error from GetContext after close")
	}
}

func TestContinuationSamplesAndFilesClone(t *testing.T) {
	dir := t.TempDir()
	writeMultilineFile(t, dir, "stack.txt")
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer s.Close()
	samples := s.Samples()
	if len(samples) != 2 {
		t.Fatalf("expected 2 samples, got %d", len(samples))
	}
	if !samples[1].Record.IsContinuation {
		t.Errorf("second sample should be continuation")
	}
	if !samples[1].Record.HasTimestamp {
		t.Errorf("second sample should have timestamp")
	}
	if samples[1].Record.Severity != parser.SeverityError {
		t.Errorf("second sample severity expected Error, got %v", samples[1].Record.Severity)
	}
	if !samples[1].Record.Timestamp.Equal(samples[0].Record.Timestamp) {
		t.Errorf("continuation timestamp mismatch")
	}
	// mutate original file overview
	s.Files()[0].SeverityCounts[parser.SeverityError] = 999
	if s.Files()[0].SeverityCounts[parser.SeverityError] != 2 {
		t.Errorf("severity count should remain 2 after mutation, got %d", s.Files()[0].SeverityCounts[parser.SeverityError])
	}
}

func BenchmarkQuery100K(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "large.jsonl")
	var buf bytes.Buffer
	baseTime := time.Date(2025, 5, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 100000; i++ {
		rec := map[string]interface{}{
			"timestamp": baseTime.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano),
			"severity":  "info",
			"service":   fmt.Sprintf("svc%d", i%10),
			"host":      fmt.Sprintf("host%d", i%5),
			"level":     "info",
			"message":   fmt.Sprintf("ok %d", i),
		}
		if i%10000 == 0 {
			rec["severity"] = "error"
			rec["level"] = "error"
			rec["message"] = "needle fail"
		}
		data, err := json.Marshal(rec)
		if err != nil {
			b.Fatalf("marshal error: %v", err)
		}
		buf.Write(data)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		b.Fatalf("failed to write large JSONL file: %v", err)
	}
	s, err := Open(path, StoreOptions{MaxSamples: 500})
	if err != nil {
		b.Fatalf("Open failed: %v", err)
	}
	defer s.Close()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		qr, err := s.Query(QueryFilter{Severities: []parser.Severity{parser.SeverityError}, QuerySubstring: "needle"})
		if err != nil {
			b.Fatalf("Query failed: %v", err)
		}
		if qr.TotalMatches != 10 {
			b.Fatalf("expected 10 matches, got %d", qr.TotalMatches)
		}
	}
}
func TestReadRecordRFC3164RolloverModTime(t *testing.T) {
	dir := t.TempDir()
	p := writeSyslogRFC3164File(t, dir, "auth.log", []string{"Dec 31 23:59:59 myhost sshd[1]: rollover"})
	modTime := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(p, modTime, modTime); err != nil {
		t.Fatal(err)
	}

	s, err := Open(p)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	rec, err := s.ReadRecord(s.Entries()[0])
	if err != nil {
		t.Fatalf("ReadRecord: %v", err)
	}
	if !rec.Record.HasTimestamp || rec.Record.Timestamp.Year() != 2025 {
		t.Fatalf("Expected timestamp year 2025 got %v", rec.Record.Timestamp)
	}
}

func TestOpenSingleEVTXFile(t *testing.T) {
	dir := t.TempDir()
	t1 := time.Date(2026, 5, 10, 14, 30, 0, 123456700, time.UTC)
	t2 := time.Date(2026, 5, 10, 14, 31, 0, 0, time.UTC)
	t3 := time.Date(2026, 5, 10, 14, 32, 0, 0, time.UTC)

	evtxPath := writeBinaryFile(t, dir, "Security.evtx", evtxtest.BuildSampleEVTXWithTimes(t1, t2, t3))
	s, err := Open(evtxPath)
	if err != nil {
		t.Fatalf("Open single evtx failed: %v", err)
	}
	defer s.Close()

	ov := s.Overview()
	if ov.TotalFiles != 1 || ov.TotalLines != 3 {
		t.Fatalf("unexpected overview counts: %+v", ov)
	}
	if ov.Files[0].Format != parser.FormatEVTX {
		t.Fatalf("Format = %q, want %q", ov.Files[0].Format, parser.FormatEVTX)
	}
	if !ov.MinTimestamp.Equal(t1) || !ov.MaxTimestamp.Equal(t3) {
		t.Fatalf("timestamps = [%v, %v], want [%v, %v]", ov.MinTimestamp, ov.MaxTimestamp, t1, t3)
	}
	if ov.SeverityCounts[parser.SeverityInfo] != 2 || ov.SeverityCounts[parser.SeverityWarn] != 1 {
		t.Fatalf("unexpected SeverityCounts: %+v", ov.SeverityCounts)
	}

	entries := s.Entries()
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(entries))
	}
	if entries[0].ChunkOffset != 4096 || entries[1].ChunkOffset != 4096 || entries[2].ChunkOffset != 4096+65536 {
		t.Fatalf("unexpected ChunkOffsets: %d, %d, %d", entries[0].ChunkOffset, entries[1].ChunkOffset, entries[2].ChunkOffset)
	}
	for i, e := range entries {
		if e.LineNum != uint32(i+1) {
			t.Fatalf("entry[%d].LineNum = %d, want %d", i, e.LineNum, i+1)
		}
	}

	raw1, err := s.ReadRawLine(entries[1])
	if err != nil {
		t.Fatalf("ReadRawLine[1]: %v", err)
	}
	if !strings.Contains(raw1, "EventID=4625") || !strings.Contains(raw1, "Audit Failure") || !strings.Contains(raw1, "TargetUserName=bob") {
		t.Fatalf("unexpected ReadRawLine[1]: %q", raw1)
	}

	rec2, err := s.ReadRecord(entries[2])
	if err != nil {
		t.Fatalf("ReadRecord[2]: %v", err)
	}
	if rec2.Record.Format != parser.FormatEVTX || rec2.RawLine != rec2.Record.Message {
		t.Fatalf("unexpected ReadRecord[2]: %+v", rec2)
	}
	if got := fmt.Sprintf("%v", rec2.Record.Fields["event_id"]); got != "7045" {
		t.Fatalf("event_id = %q, want 7045", got)
	}
	if got := fmt.Sprintf("%v", rec2.Record.Fields["ServiceInstall.ServiceName"]); got != "EvilSvc" {
		t.Fatalf("ServiceName = %q, want EvilSvc", got)
	}
}

func TestMixedDirectoryEVTXIntegration(t *testing.T) {
	dir := t.TempDir()
	t1 := time.Date(2026, 5, 10, 14, 30, 0, 0, time.UTC)
	t2 := time.Date(2026, 5, 10, 14, 31, 0, 0, time.UTC)
	t3 := time.Date(2026, 5, 10, 14, 32, 0, 0, time.UTC)

	writeBinaryFile(t, dir, "Security.evtx", evtxtest.BuildSampleEVTXWithTimes(t1, t2, t3))
	writeSyslogRFC5424File(t, dir, "auth.log", []string{
		"<38>1 2026-05-10T14:31:03Z linux01 sshd 2222 - - Failed password for bob from 10.0.0.55",
	})
	writeJSONLFile(t, dir, "app.jsonl", []map[string]interface{}{
		{"timestamp": "2026-05-10T14:30:57Z", "level": "warn", "service": "auth-gw", "message": "upstream auth spike"},
	})

	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open mixed dir failed: %v", err)
	}
	defer s.Close()

	ov := s.Overview()
	if ov.TotalFiles != 3 || ov.FormatCounts[parser.FormatEVTX] != 1 {
		t.Fatalf("unexpected mixed overview: %+v", ov)
	}

	qEq, err := s.Query(QueryFilter{FieldEquals: map[string]string{"event_id": "4625"}})
	if err != nil || qEq.TotalMatches != 1 {
		t.Fatalf("Query FieldEquals event_id=4625: total=%d err=%v", qEq.TotalMatches, err)
	}
	if qEq.Records[0].Record.Fields["IpAddress"] != "10.0.0.55" {
		t.Fatalf("expected IpAddress 10.0.0.55, got %v", qEq.Records[0].Record.Fields["IpAddress"])
	}

	qContains, err := s.Query(QueryFilter{FieldContains: map[string]string{"keywords": "Audit Failure"}})
	if err != nil || qContains.TotalMatches != 1 {
		t.Fatalf("Query FieldContains keywords: total=%d err=%v", qContains.TotalMatches, err)
	}

	qSub, err := s.Query(QueryFilter{QuerySubstring: "EvilSvc"})
	if err != nil || qSub.TotalMatches != 1 {
		t.Fatalf("Query Substring EvilSvc: total=%d err=%v", qSub.TotalMatches, err)
	}

	aggID, err := s.Aggregate(AggregateRequest{
		GroupBy: "field:event_id",
		Filter:  QueryFilter{FilePattern: "*.evtx"},
	})
	if err != nil || aggID.TotalMatched != 3 || len(aggID.Buckets) != 3 {
		t.Fatalf("Aggregate field:event_id failed: %+v err=%v", aggID, err)
	}

	aggKW, err := s.Aggregate(AggregateRequest{
		GroupBy: "field:keywords",
		Filter:  QueryFilter{FilePattern: "*.evtx"},
	})
	if err != nil || aggKW.TotalMatched != 3 {
		t.Fatalf("Aggregate field:keywords failed: %+v err=%v", aggKW, err)
	}

	lineCtx, err := s.GetContext(ContextRequest{File: "Security.evtx", LineNum: 2, Before: 1, After: 1})
	if err != nil {
		t.Fatalf("GetContext line-range failed: %v", err)
	}
	if lineCtx.Target == nil || lineCtx.Target.LineNum != 2 || len(lineCtx.Records) != 3 {
		t.Fatalf("unexpected lineCtx: target=%+v len=%d", lineCtx.Target, len(lineCtx.Records))
	}

	winCtx, err := s.GetContext(ContextRequest{Timestamp: t2, Window: 5 * time.Second})
	if err != nil {
		t.Fatalf("GetContext window failed: %v", err)
	}
	if len(winCtx.Records) != 3 {
		t.Fatalf("expected 3 correlated records within +/-5s, got %d", len(winCtx.Records))
	}
	if winCtx.Records[0].RelPath != "app.jsonl" || winCtx.Records[1].RelPath != "Security.evtx" || winCtx.Records[2].RelPath != "auth.log" {
		t.Fatalf("unexpected correlation order: %s, %s, %s", winCtx.Records[0].RelPath, winCtx.Records[1].RelPath, winCtx.Records[2].RelPath)
	}
}

func TestEVTX_CorruptPartialSalvagesValidRecords(t *testing.T) {
	dir := t.TempDir()
	evtxPath := writeBinaryFile(t, dir, "Security.evtx", evtxtest.BuildCorruptPartialEVTX())

	s, err := Open(evtxPath)
	if err != nil {
		t.Fatalf("Open corrupt partial evtx failed: %v", err)
	}
	defer s.Close()

	ov := s.Overview()
	if ov.TotalLines != 2 {
		t.Fatalf("TotalLines = %d, want 2 salvaged records", ov.TotalLines)
	}
	files := s.Files()
	if len(files) != 1 || len(files[0].Warnings) == 0 {
		t.Fatalf("expected non-empty warnings on partial corrupt evtx, got %+v", files)
	}
	origWarn := files[0].Warnings[0]
	files[0].Warnings[0] = "mutated"
	if s.Files()[0].Warnings[0] != origWarn {
		t.Fatalf("Files() Warnings slice was not defensively cloned")
	}

	if len(ov.Files) != 1 || len(ov.Files[0].Warnings) == 0 {
		t.Fatalf("expected non-empty Overview() warnings on partial corrupt evtx, got %+v", ov.Files)
	}
	origOvWarn := ov.Files[0].Warnings[0]
	ov.Files[0].Warnings[0] = "mutated"
	if s.Overview().Files[0].Warnings[0] != origOvWarn {
		t.Fatalf("Overview() Warnings slice was not defensively cloned")
	}
}

func TestEVTX_ZeroRecordNonFatal(t *testing.T) {
	dir := t.TempDir()
	evtxPath := writeBinaryFile(t, dir, "ZeroRecord.evtx", evtxtest.BuildZeroRecordEVTX())

	s, err := Open(evtxPath)
	if err != nil {
		t.Fatalf("Open zero-record corrupt evtx failed: %v", err)
	}
	defer s.Close()

	files := s.Files()
	if len(files) != 1 {
		t.Fatalf("len(Files) = %d, want 1", len(files))
	}
	if files[0].Format != parser.FormatEVTX || files[0].LineCount != 0 || len(files[0].Warnings) == 0 {
		t.Fatalf("unexpected zero-record overview: %+v", files[0])
	}
}

func TestEVTX_MixedDirIsolatesTruncatedHeader(t *testing.T) {
	dir := t.TempDir()
	truncPath := writeBinaryFile(t, dir, "Truncated.evtx", evtxtest.BuildTruncatedHeaderEVTX())
	writeSyslogRFC5424File(t, dir, "auth.log", []string{
		"<38>1 2026-05-10T14:31:03Z linux01 sshd 2222 - - Failed password for bob from 10.0.0.55",
	})
	writeJSONLFile(t, dir, "app.jsonl", []map[string]interface{}{
		{"timestamp": "2026-05-10T14:30:57Z", "level": "warn", "service": "auth-gw", "message": "upstream auth spike"},
	})

	if _, err := Open(truncPath); err == nil {
		t.Fatalf("expected single-file Open on truncated <4096-byte evtx to fail")
	}

	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open mixed dir with truncated evtx should succeed, got: %v", err)
	}
	defer s.Close()

	ov := s.Overview()
	if ov.TotalFiles != 3 || ov.TotalLines != 2 {
		t.Fatalf("unexpected overview: %+v", ov)
	}
	var foundTrunc bool
	for _, f := range s.Files() {
		if f.RelPath == "Truncated.evtx" {
			foundTrunc = true
			if f.Format != parser.FormatEVTX || f.LineCount != 0 || len(f.Warnings) == 0 {
				t.Fatalf("unexpected Truncated.evtx overview: %+v", f)
			}
		}
	}
	if !foundTrunc {
		t.Fatalf("Truncated.evtx overview missing from Files()")
	}
}

func TestEVTX_ReadAfterClose(t *testing.T) {
	dir := t.TempDir()
	evtxPath := writeBinaryFile(t, dir, "Security.evtx", evtxtest.BuildSampleEVTX())

	s, err := Open(evtxPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	entries := s.Entries()
	if len(entries) == 0 {
		t.Fatalf("expected non-empty entries")
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if _, err := s.ReadRawLine(entries[0]); err == nil {
		t.Fatalf("expected ReadRawLine after Close to return error")
	}
	if _, err := s.ReadRecord(entries[0]); err == nil {
		t.Fatalf("expected ReadRecord after Close to return error")
	}
}

func TestEVTX_MaxSamplesReservoirSampling(t *testing.T) {
	dir := t.TempDir()
	evtxPath := writeBinaryFile(t, dir, "Security.evtx", evtxtest.BuildSampleEVTX())

	s, err := Open(evtxPath, StoreOptions{MaxSamples: 2})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer s.Close()

	if s.Overview().TotalLines != 3 {
		t.Fatalf("TotalLines = %d, want 3", s.Overview().TotalLines)
	}
	if got := len(s.Samples()); got != 2 {
		t.Fatalf("len(Samples) = %d, want 2", got)
	}
}

func TestEVTX_InvalidByteOffsetRejected(t *testing.T) {
	dir := t.TempDir()
	evtxPath := writeBinaryFile(t, dir, "Security.evtx", evtxtest.BuildSampleEVTX())

	s, err := Open(evtxPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer s.Close()

	base := s.Entries()[0]
	for _, badOffset := range []int64{-1, int64(math.MaxUint32) + 1} {
		bad := base
		bad.ByteOffset = badOffset
		if _, err := s.ReadRawLine(bad); err == nil {
			t.Fatalf("expected ReadRawLine with ByteOffset=%d to fail", badOffset)
		}
		if _, err := s.ReadRecord(bad); err == nil {
			t.Fatalf("expected ReadRecord with ByteOffset=%d to fail", badOffset)
		}
	}
}

func TestAccessLog_SingleFileQueryAndAggregate(t *testing.T) {
	dir := t.TempDir()
	path := writeTextFile(t, dir, "access.log", []string{
		`192.0.2.10 - alice [14/Dec/2026:10:00:00 +0000] "GET /health HTTP/1.1" 200 128`,
		`198.51.100.25 - - [14/Dec/2026:05:00:05 -0500] "POST /api/login HTTP/1.1" 401 512 "https://example.com/login" "Mozilla/5.0"`,
		`2001:db8::1 - - [14/Dec/2026:12:00:10 +0200] "GET /api/orders HTTP/1.1" 502 - "https://example.com/" "curl/8.5.0" request_time=0.450`,
		`203.0.113.8 - - [14/Dec/2026:10:00:15 +0000] "POST /api/checkout HTTP/1.1" 502 256`,
	})

	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open access.log failed: %v", err)
	}
	defer s.Close()

	ov := s.Overview()
	if ov.TotalFiles != 1 || ov.TotalLines != 4 || ov.FormatCounts[parser.FormatAccessLog] != 1 {
		t.Fatalf("unexpected overview: %+v", ov)
	}

	q502, err := s.Query(QueryFilter{FieldEquals: map[string]string{"status": "502"}})
	if err != nil {
		t.Fatalf("Query status=502 failed: %v", err)
	}
	if q502.TotalMatches != 2 || len(q502.Records) != 2 {
		t.Fatalf("expected 2 matches for status=502, got %d", q502.TotalMatches)
	}
	if q502.Records[0].Record.Host != "2001:db8::1" || q502.Records[0].Record.Severity != parser.SeverityError {
		t.Errorf("unexpected first 502 record: %+v", q502.Records[0].Record)
	}

	qWarn, err := s.Query(QueryFilter{Severities: []parser.Severity{parser.SeverityWarn}})
	if err != nil {
		t.Fatalf("Query WARN failed: %v", err)
	}
	if qWarn.TotalMatches != 1 || qWarn.Records[0].Record.Fields["path"] != "/api/login" {
		t.Fatalf("unexpected WARN query result: %+v", qWarn)
	}

	aggStatus, err := s.Aggregate(AggregateRequest{GroupBy: "field:status"})
	if err != nil {
		t.Fatalf("Aggregate field:status failed: %v", err)
	}
	if aggStatus.TotalMatched != 4 || len(aggStatus.Buckets) != 3 {
		t.Fatalf("unexpected status aggregation: %+v", aggStatus)
	}
	if aggStatus.Buckets[0].Key != "502" || aggStatus.Buckets[0].Count != 2 {
		t.Errorf("expected top status bucket 502=2, got %+v", aggStatus.Buckets[0])
	}

	aggMethod, err := s.Aggregate(AggregateRequest{GroupBy: "field:method"})
	if err != nil {
		t.Fatalf("Aggregate field:method failed: %v", err)
	}
	if len(aggMethod.Buckets) != 2 || aggMethod.Buckets[0].Count != 2 {
		t.Errorf("unexpected method aggregation: %+v", aggMethod)
	}
}

func TestCSVAndTSV_LineNumbersQueryAggregateAndContext(t *testing.T) {
	dir := t.TempDir()
	csvPath := writeTextFile(t, dir, "events.csv", []string{
		"timestamp,level,service,host,message,region,status_code",
		`2026-12-14T10:00:00Z,info,api-gw,web-01,"Request succeeded, cached",us-east,200`,
		`2026-12-14T10:00:05Z,warn,auth,web-02,"Slow token validation",us-west,200`,
		`2026-12-14T10:00:10Z,error,billing,db-01,"Gateway timeout, retrying",us-east,504`,
	})
	tsvPath := writeTextFile(t, dir, "audit.tsv", []string{
		"event_time\tseverity\tcomponent\tactor\taction",
		"2026-12-14T10:00:02Z\tINFO\tiam\talice\tlogin",
		"2026-12-14T10:00:08Z\tWARN\tiam\tbob\tmfa_retry",
	})

	sCSV, err := Open(csvPath)
	if err != nil {
		t.Fatalf("Open events.csv failed: %v", err)
	}
	defer sCSV.Close()

	ovCSV := sCSV.Overview()
	if ovCSV.TotalLines != 3 || ovCSV.FormatCounts[parser.FormatCSV] != 1 {
		t.Fatalf("unexpected CSV overview: %+v", ovCSV)
	}
	entries := sCSV.Entries()
	if len(entries) != 3 || entries[0].LineNum != 2 || entries[2].LineNum != 4 {
		t.Fatalf("expected physical 1-based LineNum [2,3,4], got %+v", entries)
	}
	raw2, err := sCSV.ReadRawLine(entries[0])
	if err != nil || !strings.Contains(raw2, "Request succeeded, cached") {
		t.Fatalf("ReadRawLine line 2 = %q, err=%v", raw2, err)
	}
	rec2, err := sCSV.ReadRecord(entries[0])
	if err != nil || rec2.LineNum != 2 || rec2.Record.Format != parser.FormatCSV || rec2.Record.Fields["region"] != "us-east" {
		t.Fatalf("ReadRecord line 2 unexpected: %+v, err=%v", rec2, err)
	}

	qCSV, err := sCSV.Query(QueryFilter{FieldEquals: map[string]string{"region": "us-east"}, Severities: []parser.Severity{parser.SeverityError}})
	if err != nil || qCSV.TotalMatches != 1 || qCSV.Records[0].LineNum != 4 {
		t.Fatalf("CSV Query unexpected: %+v, err=%v", qCSV, err)
	}

	aggRegion, err := sCSV.Aggregate(AggregateRequest{GroupBy: "field:region"})
	if err != nil || len(aggRegion.Buckets) != 2 || aggRegion.Buckets[0].Key != "us-east" || aggRegion.Buckets[0].Count != 2 {
		t.Fatalf("CSV Aggregate field:region unexpected: %+v, err=%v", aggRegion, err)
	}

	ctxLine, err := sCSV.GetContext(ContextRequest{File: "events.csv", LineNum: 2, Before: 1, After: 1})
	if err != nil || ctxLine.Target == nil || ctxLine.Target.LineNum != 2 || len(ctxLine.Records) != 2 {
		t.Fatalf("CSV GetContext line mode unexpected: %+v, err=%v", ctxLine, err)
	}

	sTSV, err := Open(tsvPath)
	if err != nil {
		t.Fatalf("Open audit.tsv failed: %v", err)
	}
	defer sTSV.Close()
	if ovTSV := sTSV.Overview(); ovTSV.TotalLines != 2 || ovTSV.FormatCounts[parser.FormatTSV] != 1 {
		t.Fatalf("unexpected TSV overview: %+v", ovTSV)
	}
	if qTSV, err := sTSV.Query(QueryFilter{FieldEquals: map[string]string{"actor": "bob"}}); err != nil || qTSV.TotalMatches != 1 || qTSV.Records[0].LineNum != 3 {
		t.Fatalf("TSV Query unexpected: %+v, err=%v", qTSV, err)
	}
}

func TestMixedDir_AccessLogCSVAndCrossFileUTCCorrelation(t *testing.T) {
	dir := t.TempDir()
	writeTextFile(t, dir, "access.log", []string{
		`198.51.100.10 - - [14/Dec/2026:05:00:02 -0500] "POST /api/pay HTTP/1.1" 502 0`,
	})
	writeTextFile(t, dir, "events.csv", []string{
		"timestamp,level,service,message,tx_id",
		"2026-12-14T10:00:04Z,error,billing,upstream timeout,tx-99",
		"2026-12-14T10:05:00Z,info,billing,recovered,tx-100",
	})
	writeSyslogRFC5424File(t, dir, "auth.log", []string{
		"<38>1 2026-12-14T10:00:01Z host01 sshd 2222 - - Accepted key for deploy from 192.0.2.5",
	})
	writeJSONLFile(t, dir, "app.jsonl", []map[string]interface{}{
		{"timestamp": "2026-12-14T10:00:03Z", "level": "warn", "service": "gateway", "message": "retrying upstream"},
	})

	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open mixed dir failed: %v", err)
	}
	defer s.Close()

	ov := s.Overview()
	if ov.TotalFiles != 4 || ov.TotalLines != 5 {
		t.Fatalf("unexpected overview counts: %+v", ov)
	}
	if ov.FormatCounts[parser.FormatAccessLog] != 1 || ov.FormatCounts[parser.FormatCSV] != 1 ||
		ov.FormatCounts[parser.FormatSyslog5424] != 1 || ov.FormatCounts[parser.FormatJSONL] != 1 {
		t.Fatalf("unexpected FormatCounts: %+v", ov.FormatCounts)
	}

	// Correlate around access.log line 1 (10:00:02Z) with +-5s window.
	ctxRes, err := s.GetContext(ContextRequest{File: "access.log", LineNum: 1, Window: 5 * time.Second})
	if err != nil {
		t.Fatalf("GetContext window failed: %v", err)
	}
	if ctxRes.Target == nil || ctxRes.Target.Record.Format != parser.FormatAccessLog {
		t.Fatalf("unexpected target record: %+v", ctxRes.Target)
	}
	// Should include auth.log (10:00:01Z), access.log (10:00:02Z), app.jsonl (10:00:03Z), events.csv:2 (10:00:04Z),
	// and exclude events.csv:3 (10:05:00Z).
	if len(ctxRes.Records) != 4 {
		t.Fatalf("expected 4 correlated records in window, got %d: %+v", len(ctxRes.Records), ctxRes.Records)
	}
	gotOrder := []string{
		ctxRes.Records[0].RelPath,
		ctxRes.Records[1].RelPath,
		ctxRes.Records[2].RelPath,
		ctxRes.Records[3].RelPath,
	}
	wantOrder := []string{"auth.log", "access.log", "app.jsonl", "events.csv"}
	for i := range wantOrder {
		if gotOrder[i] != wantOrder[i] {
			t.Errorf("correlated[%d] = %q, want %q (all=%v)", i, gotOrder[i], wantOrder[i], gotOrder)
		}
	}
	if ctxRes.Records[3].LineNum != 2 {
		t.Errorf("expected events.csv record LineNum == 2, got %d", ctxRes.Records[3].LineNum)
	}
}

func TestCSV_HeaderOnlyBOMAndBlankLines(t *testing.T) {
	dir := t.TempDir()

	// 1. Header-only CSV (0 data rows, format preserved)
	hdrOnlyPath := writeTextFile(t, dir, "empty_data.csv", []string{
		"timestamp,level,service,message",
	})
	sHdr, err := Open(hdrOnlyPath)
	if err != nil {
		t.Fatalf("Open header-only CSV failed: %v", err)
	}
	defer sHdr.Close()
	ovHdr := sHdr.Overview()
	if ovHdr.TotalLines != 0 || len(ovHdr.Files) != 1 || ovHdr.Files[0].Format != parser.FormatCSV {
		t.Fatalf("unexpected header-only CSV overview: %+v", ovHdr)
	}

	// 2. UTF-8 BOM-prefixed CSV with interleaved blank lines preserving physical 1-based LineNum
	bomPath := filepath.Join(dir, "bom_blanks.csv")
	bomContent := "\xef\xbb\xbftimestamp,level,service,message\n" +
		"2026-12-14T10:00:00Z,info,api,first row\n" +
		"\n" +
		"2026-12-14T10:00:05Z,error,api,after blank line\n"
	if err := os.WriteFile(bomPath, []byte(bomContent), 0o644); err != nil {
		t.Fatalf("write bom_blanks.csv: %v", err)
	}
	sBOM, err := Open(bomPath)
	if err != nil {
		t.Fatalf("Open bom_blanks.csv failed: %v", err)
	}
	defer sBOM.Close()

	ovBOM := sBOM.Overview()
	if ovBOM.TotalLines != 2 || ovBOM.FormatCounts[parser.FormatCSV] != 1 {
		t.Fatalf("unexpected BOM/blanks CSV overview: %+v", ovBOM)
	}
	entries := sBOM.Entries()
	if len(entries) != 2 || entries[0].LineNum != 2 || entries[1].LineNum != 4 {
		t.Fatalf("expected physical LineNum [2, 4], got %+v", entries)
	}
	rec1, err := sBOM.ReadRecord(entries[0])
	if err != nil || !rec1.Record.HasTimestamp || rec1.Record.Severity != parser.SeverityInfo || rec1.Record.Message != "first row" {
		t.Fatalf("BOM header did not map timestamp cleanly on row 1: %+v, err=%v", rec1, err)
	}
	rec2, err := sBOM.ReadRecord(entries[1])
	if err != nil || rec2.LineNum != 4 || rec2.Record.Severity != parser.SeverityError || rec2.Record.Message != "after blank line" {
		t.Fatalf("row after blank line unexpected: %+v, err=%v", rec2, err)
	}
}

func writeGzipFile(t *testing.T, dir, name string, streams ...[]byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	var buf bytes.Buffer
	for _, stream := range streams {
		gz := gzip.NewWriter(&buf)
		if _, err := gz.Write(stream); err != nil {
			t.Fatalf("gzip write %s: %v", name, err)
		}
		if err := gz.Close(); err != nil {
			t.Fatalf("gzip close %s: %v", name, err)
		}
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write gzip file %s: %v", path, err)
	}
	return path
}

func TestGzip_FormatsQueryAggregateAndReadRecord(t *testing.T) {
	dir := t.TempDir()

	// 1. JSONL (.jsonl.gz)
	jsonlPath := writeGzipFile(t, dir, "app.jsonl.gz", []byte(
		`{"timestamp":"2026-12-14T10:00:00Z","level":"info","service":"api","message":"started"}`+"\n"+
			`{"timestamp":"2026-12-14T10:00:05Z","level":"error","service":"api","message":"db timeout","code":504}`+"\n",
	))
	sJSONL, err := Open(jsonlPath)
	if err != nil {
		t.Fatalf("Open app.jsonl.gz failed: %v", err)
	}
	defer sJSONL.Close()

	filesJSONL := sJSONL.Files()
	if len(filesJSONL) != 1 || !filesJSONL[0].Compressed || filesJSONL[0].Format != parser.FormatJSONL || filesJSONL[0].LineCount != 2 {
		t.Fatalf("unexpected jsonl.gz file overview: %+v", filesJSONL)
	}
	qErr, err := sJSONL.Query(QueryFilter{Severities: []parser.Severity{parser.SeverityError}})
	if err != nil || qErr.TotalMatches != 1 || qErr.Records[0].RelPath != "app.jsonl.gz" || qErr.Records[0].LineNum != 2 {
		t.Fatalf("jsonl.gz Query unexpected: %+v, err=%v", qErr, err)
	}
	entriesJSONL := sJSONL.Entries()
	raw2, err := sJSONL.ReadRawLine(entriesJSONL[1])
	if err != nil || !strings.Contains(raw2, "db timeout") {
		t.Fatalf("jsonl.gz ReadRawLine unexpected: %q, err=%v", raw2, err)
	}
	rec2, err := sJSONL.ReadRecord(entriesJSONL[1])
	if err != nil || rec2.RelPath != "app.jsonl.gz" || rec2.Record.Severity != parser.SeverityError {
		t.Fatalf("jsonl.gz ReadRecord unexpected: %+v, err=%v", rec2, err)
	}

	// 2. Syslog (auth.log.1.gz)
	syslogPath := writeGzipFile(t, dir, "auth.log.1.gz", []byte(
		"<38>1 2026-12-14T10:01:00Z host01 sshd 1111 - - Accepted key for alice\n"+
			"<38>1 2026-12-14T10:01:05Z host01 sshd 1112 - - Failed password for root\n",
	))
	sSyslog, err := Open(syslogPath)
	if err != nil {
		t.Fatalf("Open auth.log.1.gz failed: %v", err)
	}
	defer sSyslog.Close()

	filesSyslog := sSyslog.Files()
	if len(filesSyslog) != 1 || !filesSyslog[0].Compressed || filesSyslog[0].Format != parser.FormatSyslog5424 || filesSyslog[0].LineCount != 2 {
		t.Fatalf("unexpected auth.log.1.gz overview: %+v", filesSyslog)
	}
	ctxSyslog, err := sSyslog.GetContext(ContextRequest{File: "auth.log.1.gz", LineNum: 2, Before: 1, After: 0})
	if err != nil || ctxSyslog.Target == nil || len(ctxSyslog.Records) != 2 {
		t.Fatalf("auth.log.1.gz GetContext unexpected: %+v, err=%v", ctxSyslog, err)
	}

	// 3. Apache/Nginx Access Log (access.log.gz)
	accessPath := writeGzipFile(t, dir, "access.log.gz", []byte(
		`192.0.2.10 - - [14/Dec/2026:10:02:00 +0000] "GET /health HTTP/1.1" 200 12 "-" "kube-probe/1.28"`+"\n"+
			`198.51.100.7 - - [14/Dec/2026:10:02:01 +0000] "POST /api/pay HTTP/1.1" 502 0 "-" "curl/8.5"`+"\n",
	))
	sAccess, err := Open(accessPath)
	if err != nil {
		t.Fatalf("Open access.log.gz failed: %v", err)
	}
	defer sAccess.Close()

	filesAccess := sAccess.Files()
	if len(filesAccess) != 1 || !filesAccess[0].Compressed || filesAccess[0].Format != parser.FormatAccessLog {
		t.Fatalf("unexpected access.log.gz overview: %+v", filesAccess)
	}
	aggStatus, err := sAccess.Aggregate(AggregateRequest{GroupBy: "field:status"})
	if err != nil || aggStatus.TotalMatched != 2 || len(aggStatus.Buckets) != 2 {
		t.Fatalf("access.log.gz Aggregate unexpected: %+v, err=%v", aggStatus, err)
	}

	// 4. CSV (events.csv.gz) & TSV (audit.tsv.gz)
	csvPath := writeGzipFile(t, dir, "events.csv.gz", []byte(
		"timestamp,level,service,message,region\n"+
			"2026-12-14T10:03:00Z,info,api,ok,us-east\n"+
			"2026-12-14T10:03:05Z,error,billing,timeout,us-west\n",
	))
	sCSV, err := Open(csvPath)
	if err != nil {
		t.Fatalf("Open events.csv.gz failed: %v", err)
	}
	defer sCSV.Close()

	filesCSV := sCSV.Files()
	if len(filesCSV) != 1 || !filesCSV[0].Compressed || filesCSV[0].Format != parser.FormatCSV || filesCSV[0].LineCount != 2 {
		t.Fatalf("unexpected events.csv.gz overview: %+v", filesCSV)
	}
	entriesCSV := sCSV.Entries()
	if len(entriesCSV) != 2 || entriesCSV[0].LineNum != 2 || entriesCSV[1].LineNum != 3 {
		t.Fatalf("expected LineNum [2,3] for events.csv.gz, got %+v", entriesCSV)
	}
	rawCSV, err := sCSV.ReadRawLine(entriesCSV[0])
	if err != nil || !strings.Contains(rawCSV, "us-east") {
		t.Fatalf("events.csv.gz ReadRawLine unexpected: %q, err=%v", rawCSV, err)
	}
	recCSV, err := sCSV.ReadRecord(entriesCSV[1])
	if err != nil || recCSV.RelPath != "events.csv.gz" || recCSV.LineNum != 3 || recCSV.Record.Fields["region"] != "us-west" {
		t.Fatalf("events.csv.gz ReadRecord unexpected: %+v, err=%v", recCSV, err)
	}
	qCSV, err := sCSV.Query(QueryFilter{FieldEquals: map[string]string{"region": "us-west"}})
	if err != nil || qCSV.TotalMatches != 1 || qCSV.Records[0].LineNum != 3 {
		t.Fatalf("events.csv.gz Query unexpected: %+v, err=%v", qCSV, err)
	}
	aggRegion, err := sCSV.Aggregate(AggregateRequest{GroupBy: "field:region"})
	if err != nil || aggRegion.TotalMatched != 2 || len(aggRegion.Buckets) != 2 {
		t.Fatalf("events.csv.gz Aggregate unexpected: %+v, err=%v", aggRegion, err)
	}

	tsvPath := writeGzipFile(t, dir, "audit.tsv.gz", []byte(
		"timestamp\tlevel\tservice\tactor\n"+
			"2026-12-14T10:04:00Z\twarn\tiam\talice\n",
	))
	sTSV, err := Open(tsvPath)
	if err != nil {
		t.Fatalf("Open audit.tsv.gz failed: %v", err)
	}
	defer sTSV.Close()
	if filesTSV := sTSV.Files(); len(filesTSV) != 1 || !filesTSV[0].Compressed || filesTSV[0].Format != parser.FormatTSV || sTSV.Entries()[0].LineNum != 2 {
		t.Fatalf("unexpected audit.tsv.gz overview: %+v", filesTSV)
	}
}

func TestGzip_MultiStreamConcatenated(t *testing.T) {
	dir := t.TempDir()
	stream1 := []byte(
		"<38>1 2026-12-14T11:00:00Z node1 app 100 - - first stream line one\n" +
			"<38>1 2026-12-14T11:00:01Z node1 app 100 - - first stream line two\n",
	)
	stream2 := []byte(
		"<35>1 2026-12-14T11:00:02Z node1 app 101 - - second stream error line\n" +
			"<38>1 2026-12-14T11:00:03Z node1 app 101 - - second stream recovery\n",
	)
	path := writeGzipFile(t, dir, "multi.log.gz", stream1, stream2)

	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open multi-stream gzip failed: %v", err)
	}
	defer s.Close()

	files := s.Files()
	if len(files) != 1 || !files[0].Compressed || files[0].LineCount != 4 {
		t.Fatalf("unexpected multi.log.gz overview: %+v", files)
	}
	q1, err := s.Query(QueryFilter{Regex: "first stream"})
	if err != nil || q1.TotalMatches != 2 {
		t.Fatalf("expected 2 matches from stream 1, got %+v, err=%v", q1, err)
	}
	q2, err := s.Query(QueryFilter{Regex: "second stream"})
	if err != nil || q2.TotalMatches != 2 {
		t.Fatalf("expected 2 matches from stream 2, got %+v, err=%v", q2, err)
	}
}

func TestGzip_CorruptAndTruncatedSalvage(t *testing.T) {
	dir := t.TempDir()

	// Case A: Corrupt gzip trailer (CRC32/ISIZE) after valid JSONL content
	validPath := writeGzipFile(t, dir, "valid_tmp.jsonl.gz", []byte(
		`{"timestamp":"2026-12-14T12:00:00Z","level":"info","message":"line 1"}`+"\n"+
			`{"timestamp":"2026-12-14T12:00:01Z","level":"warn","message":"line 2"}`+"\n"+
			`{"timestamp":"2026-12-14T12:00:02Z","level":"error","message":"line 3"}`+"\n",
	))
	rawGz, err := os.ReadFile(validPath)
	if err != nil {
		t.Fatalf("read valid_tmp.jsonl.gz: %v", err)
	}
	corruptTrailer := append([]byte(nil), rawGz...)
	corruptTrailer[len(corruptTrailer)-6] ^= 0xff
	corruptTrailer[len(corruptTrailer)-5] ^= 0xff
	corruptTrailerPath := filepath.Join(dir, "corrupt_trailer.jsonl.gz")
	if err := os.WriteFile(corruptTrailerPath, corruptTrailer, 0o644); err != nil {
		t.Fatalf("write corrupt_trailer.jsonl.gz: %v", err)
	}

	sTrailer, err := Open(corruptTrailerPath)
	if err != nil {
		t.Fatalf("Open corrupt_trailer.jsonl.gz should salvage non-fatally, got: %v", err)
	}
	defer sTrailer.Close()
	filesTrailer := sTrailer.Files()
	if len(filesTrailer) != 1 || !filesTrailer[0].Compressed || filesTrailer[0].LineCount != 3 || len(filesTrailer[0].Warnings) == 0 {
		t.Fatalf("expected 3 salvaged lines + warning, got %+v", filesTrailer)
	}

	// Case B: Truncated multi-line gzip stream (cuts off trailer/tail bytes)
	var bigPayload bytes.Buffer
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&bigPayload, `{"timestamp":"2026-12-14T12:01:%02dZ","level":"info","message":"salvageable entry %02d with unique text %d"}`+"\n", i%60, i, i*17)
	}
	truncSrc := writeGzipFile(t, dir, "trunc_src.jsonl.gz", bigPayload.Bytes())
	truncRaw, err := os.ReadFile(truncSrc)
	if err != nil {
		t.Fatalf("read trunc_src.jsonl.gz: %v", err)
	}
	truncPath := filepath.Join(dir, "truncated.jsonl.gz")
	if err := os.WriteFile(truncPath, truncRaw[:len(truncRaw)-12], 0o644); err != nil {
		t.Fatalf("write truncated.jsonl.gz: %v", err)
	}

	sTrunc, err := Open(truncPath)
	if err != nil {
		t.Fatalf("Open truncated.jsonl.gz should salvage non-fatally, got: %v", err)
	}
	defer sTrunc.Close()
	filesTrunc := sTrunc.Files()
	if len(filesTrunc) != 1 || !filesTrunc[0].Compressed || filesTrunc[0].LineCount < 1 || len(filesTrunc[0].Warnings) == 0 {
		t.Fatalf("expected >=1 salvaged lines + warning on truncated gzip, got %+v", filesTrunc)
	}

	// Case C: Unrecoverable header after 0x1f 0x8b magic bytes (0 bytes salvaged)
	badHdrPath := writeBinaryFile(t, dir, "bad_header.log.gz", []byte{0x1f, 0x8b, 0x08, 0x00, 0xff, 0x00, 0xab})
	sBadHdr, err := Open(badHdrPath)
	if err != nil {
		t.Fatalf("Open bad_header.log.gz should be non-fatal, got: %v", err)
	}
	defer sBadHdr.Close()
	filesBad := sBadHdr.Files()
	if len(filesBad) != 1 || !filesBad[0].Compressed || filesBad[0].LineCount != 0 || len(filesBad[0].Warnings) == 0 {
		t.Fatalf("expected 0 lines + warning on corrupt header gzip, got %+v", filesBad)
	}
}

func TestGzip_DecompressionBombCap(t *testing.T) {
	orig := maxGzipBytes
	maxGzipBytes = 4096
	t.Cleanup(func() { maxGzipBytes = orig })

	var payload bytes.Buffer
	line := `{"timestamp":"2026-12-14T13:00:00Z","level":"info","service":"bomb","message":"repeated compressible payload padding"}` + "\n"
	for payload.Len() < 64*1024 {
		payload.WriteString(line)
	}

	dir := t.TempDir()
	bombPath := writeGzipFile(t, dir, "bomb.jsonl.gz", payload.Bytes())

	s, err := Open(bombPath)
	if err != nil {
		t.Fatalf("Open bomb.jsonl.gz failed: %v", err)
	}
	defer s.Close()

	files := s.Files()
	if len(files) != 1 || !files[0].Compressed || files[0].LineCount == 0 || files[0].LineCount >= 500 {
		t.Fatalf("expected capped LineCount in (0, 500), got %+v", files)
	}
	if len(files[0].Warnings) == 0 || !strings.Contains(files[0].Warnings[0], "capped") {
		t.Fatalf("expected decompression cap warning, got %+v", files[0].Warnings)
	}
	for _, entry := range s.Entries() {
		rec, err := s.ReadRecord(entry)
		if err != nil || rec.Record.Format != parser.FormatJSONL {
			t.Fatalf("expected complete valid JSONL line after cap trim at line %d, got %+v (err=%v)", entry.LineNum, rec, err)
		}
	}
}

func TestGzip_MixedDirUTCCorrelationAndTempCleanup(t *testing.T) {
	dir := t.TempDir()

	writeGzipFile(t, dir, "auth.log.1.gz", []byte(
		"<38>1 2026-05-10T14:30:59Z host01 sshd 2222 - - Failed password for bob from 192.0.2.99\n",
	))
	writeTextFile(t, dir, "access.log", []string{
		`192.0.2.99 - - [10/May/2026:14:31:02 +0000] "POST /api/login HTTP/1.1" 401 256 "-" "curl/8.5.0"`,
	})
	evtxtest.WriteSampleEVTX(t, dir, "Security.evtx")

	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open mixed dir failed: %v", err)
	}

	if len(s.tempPaths) != 1 {
		s.Close()
		t.Fatalf("expected 1 temp spool path for auth.log.1.gz, got %d (%v)", len(s.tempPaths), s.tempPaths)
	}
	spoolPath := s.tempPaths[0]
	if _, err := os.Stat(spoolPath); err != nil {
		s.Close()
		t.Fatalf("expected temp spool file %s to exist while store is open: %v", spoolPath, err)
	}

	ov := s.Overview()
	if ov.TotalFiles != 3 {
		s.Close()
		t.Fatalf("expected TotalFiles == 3, got %d (%+v)", ov.TotalFiles, ov.Files)
	}
	var foundGz bool
	for _, f := range ov.Files {
		if f.RelPath == "auth.log.1.gz" {
			foundGz = true
			if !f.Compressed {
				s.Close()
				t.Fatalf("expected auth.log.1.gz Compressed == true")
			}
		}
	}
	if !foundGz {
		s.Close()
		t.Fatalf("auth.log.1.gz missing from overview files")
	}

	// Correlate around access.log (14:31:02Z) with +-5s window:
	// expects auth.log.1.gz (14:30:59Z), Security.evtx DefaultT2 (14:31:00Z), access.log (14:31:02Z).
	ctxRes, err := s.GetContext(ContextRequest{File: "access.log", LineNum: 1, Window: 5 * time.Second})
	if err != nil {
		s.Close()
		t.Fatalf("GetContext cross-file UTC window failed: %v", err)
	}
	if len(ctxRes.Records) != 3 {
		s.Close()
		t.Fatalf("expected 3 correlated records across gzip+evtx+access, got %d: %+v", len(ctxRes.Records), ctxRes.Records)
	}
	wantOrder := []string{"auth.log.1.gz", "Security.evtx", "access.log"}
	for i, want := range wantOrder {
		if ctxRes.Records[i].RelPath != want {
			s.Close()
			t.Errorf("correlated[%d].RelPath = %q, want %q", i, ctxRes.Records[i].RelPath, want)
		}
	}

	if err := s.Close(); err != nil {
		t.Fatalf("Store.Close failed: %v", err)
	}
	if _, err := os.Stat(spoolPath); !os.IsNotExist(err) {
		t.Fatalf("expected temp spool file %s to be removed on Close(), stat err=%v", spoolPath, err)
	}
}

func TestGzip_BinaryPayloadSkippedWithoutTempLeak(t *testing.T) {
	dir := t.TempDir()
	writeJSONLFile(t, dir, "app.jsonl", []map[string]interface{}{
		{"timestamp": "2026-12-14T14:00:00Z", "level": "info", "message": "healthy"},
	})
	binGzPath := writeGzipFile(t, dir, "payload.bin.gz", []byte{0x7f, 'E', 'L', 'F', 0x02, 0x01, 0x01, 0x00, 0x00})

	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open mixed dir with binary gzip failed: %v", err)
	}
	defer s.Close()

	files := s.Files()
	if len(files) != 1 || files[0].RelPath != "app.jsonl" {
		t.Fatalf("expected only app.jsonl indexed, got %+v", files)
	}
	if len(s.tempPaths) != 0 {
		t.Fatalf("expected 0 retained tempPaths when binary gzip skipped, got %v", s.tempPaths)
	}

	if _, err := Open(binGzPath); err == nil {
		t.Fatalf("expected single-file Open on gzipped binary payload to return error")
	}
}

func TestGzip_ExactCapBoundaryAndNewlinelessUTF8Trim(t *testing.T) {
	orig := maxGzipBytes
	t.Cleanup(func() { maxGzipBytes = orig })

	dir := t.TempDir()

	// 1. Exact cap boundary: uncompressed == maxGzipBytes (no warning) vs maxGzipBytes + 1 (cap warning)
	exactPayload := []byte(
		`{"timestamp":"2026-12-14T15:00:00Z","level":"info","message":"line one"}` + "\n" +
			`{"timestamp":"2026-12-14T15:00:01Z","level":"warn","message":"line two"}` + "\n",
	)
	exactPath := writeGzipFile(t, dir, "exact.jsonl.gz", exactPayload)
	plusOnePath := writeGzipFile(t, dir, "plusone.jsonl.gz", append(append([]byte(nil), exactPayload...), 'x'))

	maxGzipBytes = int64(len(exactPayload))

	sExact, err := Open(exactPath)
	if err != nil {
		t.Fatalf("Open exact cap gzip failed: %v", err)
	}
	defer sExact.Close()
	if files := sExact.Files(); len(files) != 1 || files[0].LineCount != 2 || len(files[0].Warnings) != 0 {
		t.Fatalf("expected 2 lines and 0 warnings at exact cap, got %+v", files)
	}

	sPlusOne, err := Open(plusOnePath)
	if err != nil {
		t.Fatalf("Open maxBytes+1 gzip failed: %v", err)
	}
	defer sPlusOne.Close()
	if files := sPlusOne.Files(); len(files) != 1 || files[0].LineCount != 2 || len(files[0].Warnings) == 0 || !strings.Contains(files[0].Warnings[0], "capped") {
		t.Fatalf("expected 2 lines + cap warning at maxBytes+1, got %+v", files)
	}

	// 2. Single newline-less line > maxGzipBytes where a 4-byte UTF-8 rune straddles maxGzipBytes.
	prefix := "2026-12-14T15:01:00Z INFO msg="
	// Construct prefix + "😀" (4 bytes) + "trailing" so maxGzipBytes cuts after 2 bytes of "😀".
	singleLine := append([]byte(prefix), []byte("😀trailing")...)
	maxGzipBytes = int64(len(prefix) + 2)

	utf8Path := writeGzipFile(t, dir, "single_utf8.log.gz", singleLine)
	sUTF8, err := Open(utf8Path)
	if err != nil {
		t.Fatalf("Open single-line UTF-8 capped gzip failed: %v", err)
	}
	defer sUTF8.Close()

	filesUTF8 := sUTF8.Files()
	if len(filesUTF8) != 1 || filesUTF8[0].LineCount != 1 || len(filesUTF8[0].Warnings) == 0 || !strings.Contains(filesUTF8[0].Warnings[0], "capped") {
		t.Fatalf("unexpected single-line UTF-8 overview: %+v", filesUTF8)
	}
	entries := sUTF8.Entries()
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(entries))
	}
	raw, err := sUTF8.ReadRawLine(entries[0])
	if err != nil {
		t.Fatalf("ReadRawLine failed: %v", err)
	}
	if raw != prefix || !utf8.ValidString(raw) || strings.Contains(raw, "\ufffd") {
		t.Fatalf("expected incomplete trailing UTF-8 rune trimmed cleanly to %q, got %q", prefix, raw)
	}
	rec, err := sUTF8.ReadRecord(entries[0])
	if err != nil || !utf8.ValidString(rec.RawLine) || strings.Contains(rec.Record.Message, "\ufffd") {
		t.Fatalf("unexpected ReadRecord UTF-8 result: %+v, err=%v", rec, err)
	}
}

func TestGzip_ValidEmptyFile(t *testing.T) {
	dir := t.TempDir()
	emptyPath := writeGzipFile(t, dir, "empty.log.gz", []byte{})

	s, err := Open(emptyPath)
	if err != nil {
		t.Fatalf("Open valid empty gzip failed: %v", err)
	}
	files := s.Files()
	if len(files) != 1 || !files[0].Compressed || files[0].LineCount != 0 || len(files[0].Warnings) != 0 {
		s.Close()
		t.Fatalf("expected Compressed=true, LineCount=0, no warnings; got %+v", files)
	}
	if len(s.tempPaths) != 1 {
		s.Close()
		t.Fatalf("expected 1 tempPath while store is open, got %d", len(s.tempPaths))
	}
	spoolPath := s.tempPaths[0]
	if err := s.Close(); err != nil {
		t.Fatalf("Store.Close failed: %v", err)
	}
	if _, err := os.Stat(spoolPath); !os.IsNotExist(err) {
		t.Fatalf("expected empty gzip temp spool %s removed on Close(), stat err=%v", spoolPath, err)
	}
}

func TestGzip_ExtensionlessAndTarGz(t *testing.T) {
	dir := t.TempDir()

	// Extensionless gzipped syslog file (detected via 0x1f 0x8b magic header)
	extlessPath := writeGzipFile(t, dir, "rotated_syslog", []byte(
		"<38>1 2026-12-14T16:00:00Z host01 sshd 3333 - - Accepted key for deploy\n",
	))

	// Valid gzipped .tar.gz archive (512-byte POSIX tar header contains NUL padding -> fast binary skip)
	tarHeader := make([]byte, 512)
	copy(tarHeader[0:], "app.log")
	copy(tarHeader[257:], "ustar")
	writeGzipFile(t, dir, "bundle.tar.gz", tarHeader)

	sSingle, err := Open(extlessPath)
	if err != nil {
		t.Fatalf("Open extensionless gzip failed: %v", err)
	}
	defer sSingle.Close()
	if files := sSingle.Files(); len(files) != 1 || !files[0].Compressed || files[0].Format != parser.FormatSyslog5424 {
		t.Fatalf("unexpected extensionless gzip overview: %+v", files)
	}

	sDir, err := Open(dir)
	if err != nil {
		t.Fatalf("Open mixed dir with extensionless gzip + .tar.gz failed: %v", err)
	}
	defer sDir.Close()
	files := sDir.Files()
	if len(files) != 1 || files[0].RelPath != "rotated_syslog" || !files[0].Compressed {
		t.Fatalf("expected only rotated_syslog indexed and bundle.tar.gz skipped, got %+v", files)
	}
	if len(sDir.tempPaths) != 1 {
		t.Fatalf("expected only 1 temp spool path (for rotated_syslog), got %v", sDir.tempPaths)
	}
}

func TestGzip_OpenErrorCleansUpEarlierTempFiles(t *testing.T) {
	customTmp := t.TempDir()
	t.Setenv("TMPDIR", customTmp)
	t.Setenv("TMP", customTmp)
	t.Setenv("TEMP", customTmp)

	dir := t.TempDir()
	gzPath := writeGzipFile(t, dir, "a.log.gz", []byte(
		"<38>1 2026-12-14T17:00:00Z host01 app 100 - - first gzipped log\n",
	))
	gzInfo, err := os.Stat(gzPath)
	if err != nil {
		t.Fatalf("stat a.log.gz: %v", err)
	}

	// 1. Single-file error path (gzipped binary payload) leaves zero temp files in TMPDIR.
	binGzPath := writeGzipFile(t, dir, "binary.bin.gz", []byte{0x7f, 'E', 'L', 'F', 0x00, 0x01})
	if _, err := Open(binGzPath); err == nil {
		t.Fatalf("expected Open on gzipped binary file to fail")
	}
	if entries, err := os.ReadDir(customTmp); err != nil || len(entries) != 0 {
		t.Fatalf("expected empty TMPDIR after binary gzip failure, got %d entries (err=%v)", len(entries), err)
	}

	// 2. Multi-file indexing error after an earlier .gz file was already spooled:
	// verify Store.Close() (called by Open on indexFile error) removes all earlier tempPaths.
	s := &Store{
		entries:    []CompactEntry{},
		samples:    []LogRecord{},
		modTimes:   []time.Time{},
		isEVTX:     []bool{},
		csvConfigs: []csvFileConfig{},
	}
	rnd := rand.New(rand.NewSource(42))
	totalLines := 0

	if err := s.indexFile(discoveredFile{
		path:    gzPath,
		relPath: "a.log.gz",
		info:    gzInfo,
		isGzip:  true,
	}, true, StoreOptions{MaxSamples: 100}, rnd, 25, 75, &totalLines); err != nil {
		t.Fatalf("indexFile a.log.gz failed: %v", err)
	}
	if entries, err := os.ReadDir(customTmp); err != nil || len(entries) != 1 {
		_ = s.Close()
		t.Fatalf("expected 1 temp spool file in TMPDIR while open, got %d (err=%v)", len(entries), err)
	}

	missingErr := s.indexFile(discoveredFile{
		path:    filepath.Join(dir, "z_missing.log"),
		relPath: "z_missing.log",
		info:    gzInfo,
	}, true, StoreOptions{MaxSamples: 100}, rnd, 25, 75, &totalLines)
	if missingErr == nil {
		_ = s.Close()
		t.Fatalf("expected indexFile on missing file to fail")
	}

	if err := s.Close(); err != nil {
		t.Fatalf("Store.Close failed: %v", err)
	}
	if entries, err := os.ReadDir(customTmp); err != nil || len(entries) != 0 {
		t.Fatalf("expected all spooled temp files cleaned up after indexFile error + Close(), got %d in %s (err=%v)", len(entries), customTmp, err)
	}
}
