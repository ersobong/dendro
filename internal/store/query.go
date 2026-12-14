package store

import (
	"errors"
	"fmt"
	"math"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ersobong/dendro/internal/parser"
)

// AggregateRequest defines parameters for aggregation.
type AggregateRequest struct {
	GroupBy    string
	BucketSize string
	Filter     QueryFilter
	TopN       int
}

// AggregateBucket holds a key and its count.
type AggregateBucket struct {
	Key   string
	Count int
}

// AggregateResult holds aggregation output.
type AggregateResult struct {
	GroupBy      string
	Buckets      []AggregateBucket
	TotalMatched int
}

// parseBucketDuration parses bucket duration string.
func parseBucketDuration(s string) (time.Duration, error) {
	if s == "" {
		s = "1m"
	}
	// support Nd
	if strings.HasSuffix(s, "d") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil {
			return 0, err
		}
		if n <= 0 {
			return 0, errors.New("bucket duration must be > 0")
		}
		if n > int(math.MaxInt64/int64(24*time.Hour)) {
			return 0, errors.New("bucket duration overflow")
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, err
	}
	if d <= 0 {
		return 0, errors.New("bucket duration must be > 0")
	}
	return d, nil
}

// Aggregate performs aggregation on store entries.
func (s *Store) Aggregate(req AggregateRequest) (AggregateResult, error) {
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return AggregateResult{}, errors.New("store closed")
	}
	entries := s.entries
	fileOverviews := s.fileOverviews
	s.mu.RUnlock()

	// Validate GroupBy
	valid := false
	var fieldName string
	switch strings.ToLower(req.GroupBy) {
	case "severity", "file", "service", "host", "time_bucket":
		valid = true
	default:
		if strings.HasPrefix(strings.ToLower(req.GroupBy), "field:") {
			fieldName = strings.TrimSpace(req.GroupBy[len("field:"):])
			if fieldName != "" {
				valid = true
			}
		}
	}
	if !valid {
		return AggregateResult{}, errors.New("invalid GroupBy")
	}

	// Parse bucket duration
	var bucketDur time.Duration
	var err error
	if strings.EqualFold(req.GroupBy, "time_bucket") {
		bucketDur, err = parseBucketDuration(req.BucketSize)
		if err != nil {
			return AggregateResult{}, err
		}
	}

	// Precompute file allowed and severity set
	fileAllowed := make([]bool, len(fileOverviews))
	for i, ov := range fileOverviews {
		fileAllowed[i] = matchesFilePattern(ov.RelPath, req.Filter.FilePattern)
	}
	sevSet := make(map[parser.Severity]struct{})
	for _, sev := range req.Filter.Severities {
		ns := normalizeSeverity(sev)
		sevSet[ns] = struct{}{}
	}

	// Compile regex if needed
	var re *regexp.Regexp
	if req.Filter.Regex != "" {
		re, err = regexp.Compile(req.Filter.Regex)
		if err != nil {
			return AggregateResult{}, err
		}
	}

	needRaw := req.Filter.QuerySubstring != "" || re != nil
	needParse := len(req.Filter.FieldEquals) > 0 || len(req.Filter.FieldContains) > 0 || strings.EqualFold(req.GroupBy, "service") || strings.EqualFold(req.GroupBy, "host") || fieldName != ""
	lowerSubstr := strings.ToLower(req.Filter.QuerySubstring)
	// Map key to count
	counts := make(map[string]int)
	totalMatched := 0

	for _, entry := range entries {
		// File filter
		if !fileAllowed[entry.FileID] {
			continue
		}
		// Time filter
		if !req.Filter.StartTime.IsZero() {
			if entry.TimestampNano == 0 {
				continue
			}
			ts := time.Unix(0, entry.TimestampNano).UTC()
			if ts.Before(req.Filter.StartTime) {
				continue
			}
		}
		if !req.Filter.EndTime.IsZero() {
			if entry.TimestampNano == 0 {
				continue
			}
			ts := time.Unix(0, entry.TimestampNano).UTC()
			if ts.After(req.Filter.EndTime) {
				continue
			}
		}
		// Severity filter
		if len(sevSet) > 0 {
			if _, ok := sevSet[normalizeSeverity(entry.Severity)]; !ok {
				continue
			}
		}

		if needRaw {
			raw, err := s.ReadRawLine(entry)
			if err != nil {
				return AggregateResult{}, err
			}
			if lowerSubstr != "" && !strings.Contains(strings.ToLower(raw), lowerSubstr) {
				continue
			}
			if re != nil && !re.MatchString(raw) {
				continue
			}
		}
		var rec LogRecord
		if needParse {
			rec, err = s.ReadRecord(entry)
			if err != nil {
				return AggregateResult{}, err
			}
		} // Field predicates
		if len(req.Filter.FieldEquals) > 0 || len(req.Filter.FieldContains) > 0 {
			if !matchesFieldPredicates(rec, req.Filter.FieldEquals, req.Filter.FieldContains) {
				continue
			}
		}

		// Determine key
		var key string
		switch strings.ToLower(req.GroupBy) {
		case "time_bucket":
			if entry.TimestampNano == 0 {
				continue
			}
			key = time.Unix(0, entry.TimestampNano).UTC().Truncate(bucketDur).Format(time.RFC3339)
		case "severity":
			key = string(entry.Severity)
		case "file":
			key = fileOverviews[entry.FileID].RelPath
		case "service", "host":
			if needParse {
				val, ok := lookupField(rec, strings.ToLower(req.GroupBy))
				if !ok || val == "" {
					val = "(unknown)"
				}
				key = val
			} else {
				// Should not happen
				key = "(unknown)"
			}
		default:
			if fieldName != "" {
				if needParse {
					val, ok := lookupField(rec, fieldName)
					if !ok || val == "" {
						val = "(unknown)"
					}
					key = val
				} else {
					key = "(unknown)"
				}
			}
		}

		counts[key]++
		totalMatched++
	}

	// Build buckets slice
	buckets := make([]AggregateBucket, 0, len(counts))
	for k, c := range counts {
		buckets = append(buckets, AggregateBucket{Key: k, Count: c})
	}

	// Sort
	if strings.ToLower(req.GroupBy) == "time_bucket" {
		sort.Slice(buckets, func(i, j int) bool { return buckets[i].Key < buckets[j].Key })
	} else {
		sort.Slice(buckets, func(i, j int) bool {
			if buckets[i].Count == buckets[j].Count {
				return buckets[i].Key < buckets[j].Key
			}
			return buckets[i].Count > buckets[j].Count
		})
	}

	if req.TopN > 0 && len(buckets) > req.TopN {
		buckets = buckets[:req.TopN]
	}

	return AggregateResult{GroupBy: req.GroupBy, Buckets: buckets, TotalMatched: totalMatched}, nil
}

// ContextRequest defines parameters for context retrieval.
type ContextRequest struct {
	File      string
	LineNum   uint32
	Before    int
	After     int
	Timestamp time.Time
	Window    time.Duration
	Limit     int
}

// ContextResult holds target record and surrounding records.
type ContextResult struct {
	Target  *LogRecord
	Records []LogRecord
}

// GetContext retrieves context around a target record.
func (s *Store) GetContext(req ContextRequest) (ContextResult, error) {
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return ContextResult{}, errors.New("store closed")
	}
	fileOverviews := s.fileOverviews
	entries := s.entries
	s.mu.RUnlock()

	if req.Window < 0 || req.Before < 0 || req.After < 0 {
		return ContextResult{}, errors.New("window, before, and after must be >= 0")
	}
	reqFile := strings.TrimSpace(req.File)
	if req.LineNum > 0 && reqFile == "" {
		return ContextResult{}, errors.New("file is required when line_num is specified")
	}

	var fileID uint16
	found := false
	if reqFile != "" {
		cleanReq := filepath.ToSlash(filepath.Clean(reqFile))
		for _, ov := range fileOverviews {
			if ov.RelPath == reqFile || ov.Path == reqFile || ov.RelPath == cleanReq {
				fileID = ov.FileID
				found = true
				break
			}
		}
		if !found {
			matches := 0
			for _, ov := range fileOverviews {
				if filepath.Base(ov.RelPath) == reqFile {
					fileID = ov.FileID
					found = true
					matches++
				}
			}
			if matches > 1 {
				return ContextResult{}, fmt.Errorf("ambiguous file name %q", reqFile)
			}
		}
		if !found {
			return ContextResult{}, errors.New("file not found")
		}
	}
	var targetEntry *CompactEntry
	var targetRec LogRecord
	if req.LineNum > 0 {
		for _, e := range entries {
			if e.FileID == fileID && e.LineNum == req.LineNum {
				targetEntry = &e
				break
			}
		}
		if targetEntry == nil {
			return ContextResult{}, errors.New("target entry not found")
		}
		rec, err := s.ReadRecord(*targetEntry)
		if err != nil {
			return ContextResult{}, err
		}
		targetRec = rec
	}

	res := ContextResult{Target: nil, Records: []LogRecord{}}
	if targetEntry != nil {
		res.Target = &targetRec
	}

	// Window mode
	if req.Window > 0 {
		var targetTS time.Time
		if !req.Timestamp.IsZero() {
			targetTS = req.Timestamp.UTC()
		} else if targetEntry != nil {
			if targetEntry.TimestampNano == 0 {
				return ContextResult{}, errors.New("target entry has no timestamp")
			}
			targetTS = time.Unix(0, targetEntry.TimestampNano).UTC()
		} else {
			return ContextResult{}, errors.New("cannot determine target timestamp")
		}
		start := targetTS.Add(-req.Window).UnixNano()
		end := targetTS.Add(req.Window).UnixNano()
		// Collect matching entries
		var windowEntries []CompactEntry
		for _, e := range entries {
			if e.TimestampNano == 0 {
				continue
			}
			ts := e.TimestampNano
			if ts >= start && ts <= end {
				windowEntries = append(windowEntries, e)
			}
		}
		sort.Slice(windowEntries, func(i, j int) bool {
			if windowEntries[i].TimestampNano == windowEntries[j].TimestampNano {
				if windowEntries[i].FileID == windowEntries[j].FileID {
					return windowEntries[i].LineNum < windowEntries[j].LineNum
				}
				return windowEntries[i].FileID < windowEntries[j].FileID
			}
			return windowEntries[i].TimestampNano < windowEntries[j].TimestampNano
		})
		limit := 100
		if req.Limit > 0 {
			limit = req.Limit
		}
		if len(windowEntries) > limit {
			windowEntries = windowEntries[:limit]
		}
		for _, e := range windowEntries {
			rec, err := s.ReadRecord(e)
			if err != nil {
				return ContextResult{}, err
			}
			res.Records = append(res.Records, rec)
		}
		return res, nil
	}

	// Line range mode
	if reqFile == "" || req.LineNum == 0 {
		return ContextResult{}, errors.New("file and line number required for line range mode")
	}
	before := 5
	after := 5
	if req.Before > 0 {
		before = req.Before
	}
	if req.After > 0 {
		after = req.After
	}
	startLine := int(req.LineNum) - before
	if startLine < 1 {
		startLine = 1
	}
	endLine := int(req.LineNum) + after
	for _, e := range entries {
		if e.FileID != fileID {
			continue
		}
		if int(e.LineNum) >= startLine && int(e.LineNum) <= endLine {
			rec, err := s.ReadRecord(e)
			if err != nil {
				return ContextResult{}, err
			}
			res.Records = append(res.Records, rec)
		}
	}
	return res, nil
}

type OverviewReport struct {
	Files          []FileOverview
	TotalFiles     int
	TotalLines     int
	FormatCounts   map[string]int
	MinTimestamp   time.Time
	MaxTimestamp   time.Time
	SeverityCounts map[parser.Severity]int
}

// Overview returns a summary of the Store's contents.
func (s *Store) Overview() OverviewReport {
	s.mu.RLock()
	defer s.mu.RUnlock()

	report := OverviewReport{
		Files:          make([]FileOverview, len(s.fileOverviews)),
		FormatCounts:   make(map[string]int),
		SeverityCounts: make(map[parser.Severity]int),
	}
	copy(report.Files, s.fileOverviews)
	for i, ov := range report.Files {
		if ov.SeverityCounts != nil {
			cloned := make(map[parser.Severity]int, len(ov.SeverityCounts))
			for k, v := range ov.SeverityCounts {
				cloned[k] = v
			}
			report.Files[i].SeverityCounts = cloned
		}
		if ov.Warnings != nil {
			clonedWarnings := make([]string, len(ov.Warnings))
			copy(clonedWarnings, ov.Warnings)
			report.Files[i].Warnings = clonedWarnings
		}
	}
	report.TotalFiles = len(s.fileOverviews)

	for _, ov := range s.fileOverviews {
		report.TotalLines += ov.LineCount
		if ov.Format != "" {
			report.FormatCounts[ov.Format]++
		}
		for sev, cnt := range ov.SeverityCounts {
			report.SeverityCounts[sev] += cnt
		}
		if !ov.MinTimestamp.IsZero() && (report.MinTimestamp.IsZero() || ov.MinTimestamp.Before(report.MinTimestamp)) {
			report.MinTimestamp = ov.MinTimestamp.UTC()
		}
		if !ov.MaxTimestamp.IsZero() && (report.MaxTimestamp.IsZero() || ov.MaxTimestamp.After(report.MaxTimestamp)) {
			report.MaxTimestamp = ov.MaxTimestamp.UTC()
		}
	}
	return report
}

// QueryFilter specifies criteria for querying log entries.
type QueryFilter struct {
	FilePattern    string
	StartTime      time.Time
	EndTime        time.Time
	Severities     []parser.Severity
	FieldEquals    map[string]string
	FieldContains  map[string]string
	QuerySubstring string
	Regex          string
	Limit          int
	Offset         int
}

// QueryResult holds the result of a query.
type QueryResult struct {
	Records      []LogRecord
	TotalMatches int
	Limit        int
	Offset       int
}

// Query retrieves log records matching the provided filter.
func (s *Store) Query(filter QueryFilter) (QueryResult, error) {
	if filter.Limit <= 0 {
		filter.Limit = 50
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}

	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return QueryResult{}, errors.New("store closed")
	}
	entries := s.entries
	fileOverviews := s.fileOverviews
	s.mu.RUnlock()

	var re *regexp.Regexp
	var err error
	if filter.Regex != "" {
		re, err = regexp.Compile(filter.Regex)
		if err != nil {
			return QueryResult{}, err
		}
	}

	// Precompute file allowed flags
	fileAllowed := make([]bool, len(fileOverviews))
	for i, ov := range fileOverviews {
		fileAllowed[i] = matchesFilePattern(ov.RelPath, filter.FilePattern)
	}

	// Precompute severity set
	sevSet := make(map[parser.Severity]struct{})
	for _, sev := range filter.Severities {
		ns := normalizeSeverity(sev)
		sevSet[ns] = struct{}{}
	}

	results := []LogRecord{}
	totalMatches := 0
	needRaw := filter.QuerySubstring != "" || re != nil
	needParsed := len(filter.FieldEquals) > 0 || len(filter.FieldContains) > 0
	lowerSubstr := strings.ToLower(filter.QuerySubstring)

	for _, entry := range entries {
		// File filter
		if !fileAllowed[entry.FileID] {
			continue
		}
		// Time filter
		if !filter.StartTime.IsZero() {
			if entry.TimestampNano == 0 {
				continue
			}
			ts := time.Unix(0, entry.TimestampNano).UTC()
			if ts.Before(filter.StartTime) {
				continue
			}
		}
		if !filter.EndTime.IsZero() {
			if entry.TimestampNano == 0 {
				continue
			}
			ts := time.Unix(0, entry.TimestampNano).UTC()
			if ts.After(filter.EndTime) {
				continue
			}
		}
		// Severity filter
		if len(sevSet) > 0 {
			if _, ok := sevSet[normalizeSeverity(entry.Severity)]; !ok {
				continue
			}
		}

		if matched, rec, shouldAppend, err := s.evalQueryEntry(entry, needRaw, needParsed, lowerSubstr, re, filter, totalMatches, len(results)); err != nil {
			return QueryResult{}, err
		} else if matched {
			totalMatches++
			if shouldAppend {
				results = append(results, rec)
			}
		}
	}
	return QueryResult{Records: results, TotalMatches: totalMatches, Limit: filter.Limit, Offset: filter.Offset}, nil
}

func matchesFilePattern(relPath, pattern string) bool {
	if len(pattern) == 0 {
		return true
	}
	if ok, err := path.Match(pattern, relPath); err == nil && ok {
		return true
	}
	if ok, err := filepath.Match(pattern, relPath); err == nil && ok {
		return true
	}
	base := filepath.Base(relPath)
	if ok, err := path.Match(pattern, base); err == nil && ok {
		return true
	}
	if ok, err := filepath.Match(pattern, base); err == nil && ok {
		return true
	}
	return strings.Contains(strings.ToLower(relPath), strings.ToLower(pattern))
}

// normalizeSeverity normalizes a severity value.
func normalizeSeverity(sev parser.Severity) parser.Severity {
	return parser.NormalizeSeverity(string(sev))
}

// matchesFieldPredicates checks FieldEquals and FieldContains against a record.
func matchesFieldPredicates(rec LogRecord, equals, contains map[string]string) bool {
	for k, v := range equals {
		val, ok := lookupField(rec, k)
		if !ok {
			return false
		}
		if val != v {
			if !(strings.EqualFold(k, "level") || strings.EqualFold(k, "severity")) {
				return false
			}
			normVal := parser.NormalizeSeverity(val)
			normWant := parser.NormalizeSeverity(v)
			if !strings.EqualFold(val, v) && (normVal == parser.SeverityUnknown || normVal != normWant) {
				return false
			}
		}
	}
	for k, substr := range contains {
		val, ok := lookupField(rec, k)
		if !ok || !strings.Contains(strings.ToLower(val), strings.ToLower(substr)) {
			return false
		}
	}
	return true
}

// lookupField retrieves a field value from a record, checking canonical fields first.
func lookupField(rec LogRecord, key string) (string, bool) {
	if val, ok := rec.Record.Fields[key]; ok {
		if val == nil {
			return "", false
		}
		return fmt.Sprintf("%v", val), true
	}
	switch strings.ToLower(key) {
	case "host":
		if rec.Record.Host != "" {
			return rec.Record.Host, true
		}
	case "service":
		if rec.Record.Service != "" {
			return rec.Record.Service, true
		}
	case "pid":
		if rec.Record.PID != "" {
			return rec.Record.PID, true
		}
	case "level", "severity":
		if string(rec.Record.Severity) != "" {
			return string(rec.Record.Severity), true
		}
	case "message", "msg":
		if rec.Record.Message != "" {
			return rec.Record.Message, true
		}
	case "format":
		if rec.Record.Format != "" {
			return rec.Record.Format, true
		}
	}
	for k, v := range rec.Record.Fields {
		if strings.EqualFold(k, key) {
			if v == nil {
				return "", false
			}
			return fmt.Sprintf("%v", v), true
		}
	}
	return "", false
}
