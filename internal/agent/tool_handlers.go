package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/ersobong/dendro/internal/parser"
	"github.com/ersobong/dendro/internal/schema"
	"github.com/ersobong/dendro/internal/store"
)

type formattedRecord struct {
	Citation   string         `json:"citation"`
	File       string         `json:"file"`
	Line       uint32         `json:"line"`
	Timestamp  string         `json:"timestamp,omitempty"`
	Severity   string         `json:"severity"`
	Host       string         `json:"host,omitempty"`
	Service    string         `json:"service,omitempty"`
	PID        string         `json:"pid,omitempty"`
	Message    string         `json:"message,omitempty"`
	Fields     map[string]any `json:"fields,omitempty"`
	RawPreview string         `json:"raw_preview"`
}

type toolFilterArgs struct {
	FilePattern    string            `json:"file_pattern"`
	StartTime      string            `json:"start_time"`
	EndTime        string            `json:"end_time"`
	Severities     []string          `json:"severities"`
	FieldEquals    map[string]string `json:"field_equals"`
	FieldContains  map[string]string `json:"field_contains"`
	QuerySubstring string            `json:"query_substring"`
	Regex          string            `json:"regex"`
}

func (a *Agent) execGetLogOverview(argsJSON string) (string, error) {
	var args struct{}
	if err := decodeToolArgs(argsJSON, &args); err != nil {
		return "", fmt.Errorf("invalid arguments for get_log_overview: %w", err)
	}
	ov := a.store.Overview()
	type fileOut struct {
		RelPath         string                  `json:"rel_path"`
		Format          string                  `json:"format"`
		TimestampLayout string                  `json:"timestamp_layout,omitempty"`
		LineCount       int                     `json:"line_count"`
		MinTimestamp    string                  `json:"min_timestamp,omitempty"`
		MaxTimestamp    string                  `json:"max_timestamp,omitempty"`
		SeverityCounts  map[parser.Severity]int `json:"severity_counts"`
	}
	files := make([]fileOut, 0, len(ov.Files))
	for _, f := range ov.Files {
		fo := fileOut{
			RelPath:         f.RelPath,
			Format:          f.Format,
			TimestampLayout: f.TimestampLayout,
			LineCount:       f.LineCount,
			SeverityCounts:  f.SeverityCounts,
		}
		if !f.MinTimestamp.IsZero() {
			fo.MinTimestamp = f.MinTimestamp.UTC().Format(time.RFC3339Nano)
		}
		if !f.MaxTimestamp.IsZero() {
			fo.MaxTimestamp = f.MaxTimestamp.UTC().Format(time.RFC3339Nano)
		}
		files = append(files, fo)
	}
	out := struct {
		Files          []fileOut               `json:"files"`
		TotalFiles     int                     `json:"total_files"`
		TotalLines     int                     `json:"total_lines"`
		FormatCounts   map[string]int          `json:"format_counts"`
		MinTimestamp   string                  `json:"min_timestamp,omitempty"`
		MaxTimestamp   string                  `json:"max_timestamp,omitempty"`
		SeverityCounts map[parser.Severity]int `json:"severity_counts"`
	}{
		Files:          files,
		TotalFiles:     ov.TotalFiles,
		TotalLines:     ov.TotalLines,
		FormatCounts:   ov.FormatCounts,
		SeverityCounts: ov.SeverityCounts,
	}
	if !ov.MinTimestamp.IsZero() {
		out.MinTimestamp = ov.MinTimestamp.UTC().Format(time.RFC3339Nano)
	}
	if !ov.MaxTimestamp.IsZero() {
		out.MaxTimestamp = ov.MaxTimestamp.UTC().Format(time.RFC3339Nano)
	}
	return marshalCompactJSON(out)
}

func decodeToolArgs(argsJSON string, dst any) error {
	trimmed := strings.TrimSpace(argsJSON)
	if trimmed == "" || trimmed == "{}" {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("unexpected trailing JSON data")
		}
		return err
	}
	return nil
}

func (a *Agent) execGetInferredSchema(argsJSON string) (string, error) {
	var args struct {
		Category string `json:"category"`
	}
	if err := decodeToolArgs(argsJSON, &args); err != nil {
		return "", fmt.Errorf("invalid arguments for get_inferred_schema: %w", err)
	}
	cat := strings.ToLower(strings.TrimSpace(args.Category))
	if cat == "" {
		cat = "all"
	}
	rep := a.Schema()
	switch cat {
	case "all":
	case "canonical":
		rep.DynamicFields = []schema.FieldProfile{}
	case "dynamic":
		rep.CanonicalFields = []schema.FieldProfile{}
	default:
		return "", fmt.Errorf("invalid category %q (expected all, canonical, or dynamic)", args.Category)
	}
	return marshalCompactJSON(rep)
}

func (a *Agent) execQueryLogs(argsJSON string) (string, error) {
	var args struct {
		toolFilterArgs
		Limit  int `json:"limit"`
		Offset int `json:"offset"`
	}
	if err := decodeToolArgs(argsJSON, &args); err != nil {
		return "", fmt.Errorf("invalid arguments for query_logs: %w", err)
	}
	filter, err := a.buildQueryFilter(args.toolFilterArgs)
	if err != nil {
		return "", err
	}
	limit := args.Limit
	if limit < 0 {
		return "", errors.New("limit must be >= 0")
	}
	if limit == 0 {
		limit = a.budget.QueryDefaultLimit
		if limit <= 0 {
			limit = DefaultQueryLimit
		}
	} else if limit > a.budget.QueryMaxLimit {
		limit = a.budget.QueryMaxLimit
		if limit <= 0 {
			limit = MaxQueryLimit
		}
	}
	offset := args.Offset
	if offset < 0 {
		return "", errors.New("offset must be >= 0")
	}
	filter.Limit = limit
	filter.Offset = offset

	res, err := a.store.Query(filter)
	if err != nil {
		return "", err
	}
	formatted := a.formatRecords(res.Records)
	out := struct {
		TotalMatches  int               `json:"total_matches"`
		ReturnedCount int               `json:"returned_count"`
		Limit         int               `json:"limit"`
		Offset        int               `json:"offset"`
		HasMore       bool              `json:"has_more"`
		Records       []formattedRecord `json:"records"`
	}{
		TotalMatches:  res.TotalMatches,
		ReturnedCount: len(formatted),
		Limit:         res.Limit,
		Offset:        res.Offset,
		HasMore:       res.Offset+len(formatted) < res.TotalMatches,
		Records:       formatted,
	}
	return marshalCompactJSON(out)
}

func (a *Agent) execAggregateLogs(argsJSON string) (string, error) {
	var args struct {
		toolFilterArgs
		GroupBy    string `json:"group_by"`
		BucketSize string `json:"bucket_size"`
		TopN       int    `json:"top_n"`
	}
	if err := decodeToolArgs(argsJSON, &args); err != nil {
		return "", fmt.Errorf("invalid arguments for aggregate_logs: %w", err)
	}
	groupBy := strings.TrimSpace(args.GroupBy)
	if groupBy == "" {
		return "", errors.New("group_by is required")
	}
	bucketSize := strings.TrimSpace(args.BucketSize)
	if strings.EqualFold(groupBy, "time_bucket") && bucketSize == "" {
		bucketSize = "1h"
	}
	topN := args.TopN
	if args.TopN < 0 {
		return "", errors.New("top_n must be >= 0")
	}
	if topN == 0 {
		topN = DefaultAggregateTopN
	} else if topN > MaxAggregateTopN {
		topN = MaxAggregateTopN
	}
	filter, err := a.buildQueryFilter(args.toolFilterArgs)
	if err != nil {
		return "", err
	}
	res, err := a.store.Aggregate(store.AggregateRequest{
		GroupBy:    groupBy,
		BucketSize: bucketSize,
		Filter:     filter,
		TopN:       topN,
	})
	if err != nil {
		return "", err
	}
	if res.Buckets == nil {
		res.Buckets = []store.AggregateBucket{}
	}
	out := struct {
		GroupBy      string                  `json:"group_by"`
		TotalMatched int                     `json:"total_matched"`
		Buckets      []store.AggregateBucket `json:"buckets"`
	}{
		GroupBy:      res.GroupBy,
		TotalMatched: res.TotalMatched,
		Buckets:      res.Buckets,
	}
	return marshalCompactJSON(out)
}

func (a *Agent) execGetLogContext(argsJSON string) (string, error) {
	var args struct {
		File      string `json:"file"`
		LineNum   int    `json:"line_num"`
		Before    *int   `json:"before"`
		After     *int   `json:"after"`
		Timestamp string `json:"timestamp"`
		Window    string `json:"window"`
	}
	if err := decodeToolArgs(argsJSON, &args); err != nil {
		return "", fmt.Errorf("invalid arguments for get_log_context: %w", err)
	}
	if args.LineNum < 0 || int64(args.LineNum) > math.MaxUint32 {
		return "", fmt.Errorf("line_num must be between 0 and %d", uint32(math.MaxUint32))
	}
	maxContextLines := a.budget.ContextMaxLines
	if maxContextLines <= 0 {
		maxContextLines = MaxContextLines
	}
	defLines := DefaultContextLines
	if defLines > maxContextLines {
		defLines = maxContextLines
	}
	before := defLines
	if args.Before != nil {
		if *args.Before < 0 {
			return "", errors.New("before must be >= 0")
		}
		before = *args.Before
		if before > maxContextLines {
			before = maxContextLines
		}
	}
	after := defLines
	if args.After != nil {
		if *args.After < 0 {
			return "", errors.New("after must be >= 0")
		}
		after = *args.After
		if after > maxContextLines {
			after = maxContextLines
		}
	}
	var ts time.Time
	if strings.TrimSpace(args.Timestamp) != "" {
		parsed, err := a.parseToolTimestamp(args.Timestamp)
		if err != nil {
			return "", fmt.Errorf("invalid timestamp: %w", err)
		}
		ts = parsed
	}
	var win time.Duration
	if strings.TrimSpace(args.Window) != "" {
		parsed, err := parseWindowDuration(args.Window)
		if err != nil {
			return "", fmt.Errorf("invalid window: %w", err)
		}
		win = parsed
	}
	if win == 0 && (strings.TrimSpace(args.File) == "" || args.LineNum <= 0) {
		return "", errors.New("file and line_num (> 0) are required when window is not set")
	}

	maxWindowResults := a.budget.ContextMaxWindowResults
	if maxWindowResults <= 0 {
		maxWindowResults = MaxContextWindowResults
	}
	res, err := a.store.GetContext(store.ContextRequest{
		File:      strings.TrimSpace(args.File),
		LineNum:   uint32(args.LineNum),
		Before:    before,
		After:     after,
		Timestamp: ts,
		Window:    win,
		Limit:     maxWindowResults + 1,
	})
	if err != nil {
		return "", err
	}
	truncated := len(res.Records) > maxWindowResults
	if truncated {
		res.Records = res.Records[:maxWindowResults]
	}
	var target *formattedRecord
	if res.Target != nil {
		tr := a.formatRecord(*res.Target)
		target = &tr
	}
	records := a.formatRecords(res.Records)
	out := struct {
		Target    *formattedRecord  `json:"target,omitempty"`
		Count     int               `json:"count"`
		Truncated bool              `json:"truncated,omitempty"`
		Records   []formattedRecord `json:"records"`
	}{
		Target:    target,
		Count:     len(records),
		Truncated: truncated,
		Records:   records,
	}
	return marshalCompactJSON(out)
}

func (a *Agent) buildQueryFilter(args toolFilterArgs) (store.QueryFilter, error) {
	var f store.QueryFilter
	f.FilePattern = strings.TrimSpace(args.FilePattern)
	f.FieldEquals = args.FieldEquals
	f.FieldContains = args.FieldContains
	f.QuerySubstring = args.QuerySubstring
	f.Regex = args.Regex

	if strings.TrimSpace(args.StartTime) != "" {
		ts, err := a.parseToolTimestamp(args.StartTime)
		if err != nil {
			return store.QueryFilter{}, fmt.Errorf("invalid start_time: %w", err)
		}
		f.StartTime = ts
	}
	if strings.TrimSpace(args.EndTime) != "" {
		ts, err := a.parseToolTimestamp(args.EndTime)
		if err != nil {
			return store.QueryFilter{}, fmt.Errorf("invalid end_time: %w", err)
		}
		f.EndTime = ts
	}
	for _, s := range args.Severities {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		sev := parser.NormalizeSeverity(trimmed)
		if sev == parser.SeverityUnknown && !strings.EqualFold(trimmed, "unknown") {
			return store.QueryFilter{}, fmt.Errorf("invalid severity %q", s)
		}
		f.Severities = append(f.Severities, sev)
	}
	return f, nil
}

func (a *Agent) parseToolTimestamp(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, errors.New("empty timestamp")
	}
	ov := a.store.Overview()
	refTime := ov.MaxTimestamp
	if refTime.IsZero() {
		refTime = ov.MinTimestamp
	}
	if refTime.IsZero() {
		refTime = time.Now().UTC()
	}
	ts, _, _, ok := parser.NewTimestampDetector(refTime).ParseValue(s)
	if !ok {
		return time.Time{}, fmt.Errorf("unrecognized timestamp format %q", raw)
	}
	return ts.UTC(), nil
}

func parseWindowDuration(raw string) (time.Duration, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, errors.New("empty duration")
	}
	if strings.HasSuffix(strings.ToLower(s), "d") {
		numStr := strings.TrimSpace(s[:len(s)-1])
		n, err := strconv.Atoi(numStr)
		if err != nil {
			return 0, err
		}
		if n <= 0 {
			return 0, errors.New("duration must be > 0")
		}
		if n > int(math.MaxInt64/int64(24*time.Hour)) {
			return 0, errors.New("duration overflow")
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, err
	}
	if d <= 0 {
		return 0, errors.New("duration must be > 0")
	}
	return d, nil
}

func (a *Agent) formatRecords(records []store.LogRecord) []formattedRecord {
	out := make([]formattedRecord, 0, len(records))
	for _, rec := range records {
		out = append(out, a.formatRecord(rec))
	}
	return out
}

func (a *Agent) formatRecord(rec store.LogRecord) formattedRecord {
	previewRunes := a.budget.MaxLinePreviewRunes
	if previewRunes <= 0 {
		previewRunes = MaxLinePreviewRunes
	}
	fr := formattedRecord{
		Citation:   fmt.Sprintf("[%s:%d]", rec.RelPath, rec.LineNum),
		File:       rec.RelPath,
		Line:       rec.LineNum,
		Severity:   string(rec.Record.Severity),
		Host:       rec.Record.Host,
		Service:    rec.Record.Service,
		PID:        rec.Record.PID,
		Message:    truncateRunes(rec.Record.Message, previewRunes),
		Fields:     truncateFields(rec.Record.Fields, previewRunes),
		RawPreview: truncateRunes(rec.RawLine, previewRunes),
	}
	if rec.Record.HasTimestamp {
		fr.Timestamp = rec.Record.Timestamp.UTC().Format(time.RFC3339Nano)
	}
	return fr
}

func truncateFields(fields map[string]any, maxRunes int) map[string]any {
	if len(fields) == 0 {
		return nil
	}
	out := make(map[string]any, len(fields))
	for k, v := range fields {
		out[k] = truncateAny(v, maxRunes)
	}
	return out
}

func truncateAny(v any, maxRunes int) any {
	switch tv := v.(type) {
	case string:
		return truncateRunes(tv, maxRunes)
	case map[string]any:
		if tv == nil {
			return nil
		}
		if len(tv) == 0 {
			return map[string]any{}
		}
		return truncateFields(tv, maxRunes)
	case []any:
		if tv == nil {
			return nil
		}
		out := make([]any, len(tv))
		for i, elem := range tv {
			out[i] = truncateAny(elem, maxRunes)
		}
		return out
	case []string:
		if tv == nil {
			return nil
		}
		out := make([]string, len(tv))
		for i, s := range tv {
			out[i] = truncateRunes(s, maxRunes)
		}
		return out
	default:
		return v
	}
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

func marshalCompactJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
