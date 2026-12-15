package parser

import (
	"encoding/csv"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// CSVSchema describes a delimited tabular log file's header layout.
type CSVSchema struct {
	Format  string
	Comma   rune
	Headers []string
}

// ParseRow parses a single data row according to the schema.
func (s CSVSchema) ParseRow(line string, det *TimestampDetector) (ParsedRecord, bool) {
	return ParseCSVRowWithDetector(line, s.Headers, s.Comma, s.Format, det)
}

var (
	csvTimestampAliases = map[string]bool{
		"timestamp":  true,
		"time":       true,
		"ts":         true,
		"datetime":   true,
		"date":       true,
		"created_at": true,
		"@timestamp": true,
		"event_time": true,
	}
	csvSeverityAliases = map[string]bool{
		"level":        true,
		"severity":     true,
		"log_level":    true,
		"lvl":          true,
		"status_level": true,
	}
	csvServiceAliases = map[string]bool{
		"service":     true,
		"app":         true,
		"application": true,
		"component":   true,
		"source":      true,
		"logger":      true,
	}
	csvHostAliases = map[string]bool{
		"host":     true,
		"hostname": true,
		"computer": true,
		"node":     true,
		"server":   true,
	}
	csvPIDAliases = map[string]bool{
		"pid":        true,
		"process_id": true,
	}
	csvMessageAliases = map[string]bool{
		"message":     true,
		"msg":         true,
		"description": true,
		"summary":     true,
		"event":       true,
		"detail":      true,
	}
)

// ParseCSVHeader parses a CSV or TSV header line into trimmed column names.
func ParseCSVHeader(line string, comma rune) ([]string, bool) {
	if comma == 0 {
		comma = ','
	}
	trimmed := strings.TrimPrefix(line, "\ufeff")
	if strings.TrimSpace(trimmed) == "" {
		return nil, false
	}
	cells, ok := readSingleCSVLine(trimmed, comma)
	if !ok || len(cells) < 2 {
		return nil, false
	}

	headers := make([]string, len(cells))
	nonEmpty := 0
	for i, c := range cells {
		h := strings.TrimSpace(c)
		headers[i] = h
		if h != "" {
			nonEmpty++
		}
	}
	if nonEmpty < 2 {
		return nil, false
	}
	return headers, true
}

// ParseCSVRow parses a single CSV or TSV data row using headers into a ParsedRecord.
func ParseCSVRow(line string, headers []string, comma rune, format string) (ParsedRecord, bool) {
	return ParseCSVRowWithDetector(line, headers, comma, format, nil)
}

// ParseCSVRow parses a single CSV or TSV data row using the Parser's cached TimestampDetector.
func (p *Parser) ParseCSVRow(line string, headers []string, comma rune, format string) (ParsedRecord, bool) {
	var det *TimestampDetector
	if p != nil {
		det = p.det
	}
	return ParseCSVRowWithDetector(line, headers, comma, format, det)
}

// ParseCSVRowWithDetector parses a single CSV or TSV data row using headers and det.
// Note: store.Open indexes CSV/TSV files line-by-line, so RFC 4180 multi-line quoted
// newlines inside a single cell fall back to ParseLine per physical line.
func ParseCSVRowWithDetector(line string, headers []string, comma rune, format string, det *TimestampDetector) (ParsedRecord, bool) {
	if len(headers) == 0 || strings.TrimSpace(line) == "" {
		return ParsedRecord{}, false
	}
	if comma == 0 {
		comma = ','
	}
	if format == "" {
		if comma == '\t' {
			format = FormatTSV
		} else {
			format = FormatCSV
		}
	}
	if det == nil {
		det = NewTimestampDetector(time.Time{})
	}

	cells, ok := readSingleCSVLine(line, comma)
	if !ok || len(cells) == 0 {
		return ParsedRecord{}, false
	}

	pr := ParsedRecord{
		Format:   format,
		Severity: SeverityUnknown,
		Fields:   make(map[string]any),
	}

	consumed := make([]bool, len(cells))

	// 1. Canonical Timestamp (by header alias first).
	for i, cell := range cells {
		if i >= len(headers) {
			break
		}
		h := strings.ToLower(strings.TrimSpace(headers[i]))
		val := strings.TrimSpace(cell)
		if val == "" || !csvTimestampAliases[h] {
			continue
		}
		if ts, layout, raw, parsed := det.ParseValue(val); parsed {
			pr.Timestamp = ts
			pr.HasTimestamp = true
			pr.TimestampLayout = layout
			pr.RawTimestamp = raw
			consumed[i] = true
			break
		}
	}
	// Fallback: first cell matching ParseValue if no timestamp header matched.
	if !pr.HasTimestamp {
		for i, cell := range cells {
			if i < len(headers) {
				lh := strings.ToLower(strings.TrimSpace(headers[i]))
				// Avoid treating obvious integer ID/metric/port/bytes columns as Unix epoch timestamps.
				if isNonTimestampCSVHeader(lh) {
					continue
				}
			}
			val := strings.TrimSpace(cell)
			if val == "" {
				continue
			}
			if ts, layout, raw, parsed := det.ParseValue(val); parsed {
				pr.Timestamp = ts
				pr.HasTimestamp = true
				pr.TimestampLayout = layout
				pr.RawTimestamp = raw
				consumed[i] = true
				break
			}
		}
	}

	// 2. Canonical Severity, Service, Host, PID, Message.
	for i, cell := range cells {
		if i >= len(headers) {
			break
		}
		h := strings.ToLower(strings.TrimSpace(headers[i]))
		val := strings.TrimSpace(cell)
		if val == "" {
			continue
		}
		switch {
		case pr.Severity == SeverityUnknown && csvSeverityAliases[h]:
			if sev := NormalizeSeverity(val); sev != SeverityUnknown {
				pr.Severity = sev
				consumed[i] = true
			}
		case pr.Service == "" && csvServiceAliases[h]:
			pr.Service = val
			consumed[i] = true
		case pr.Host == "" && csvHostAliases[h]:
			pr.Host = val
			consumed[i] = true
		case pr.PID == "" && csvPIDAliases[h]:
			pr.PID = val
			consumed[i] = true
		case pr.Message == "" && csvMessageAliases[h]:
			pr.Message = val
			consumed[i] = true
		}
	}

	// 3. Remaining non-empty columns mapped to Fields[headerName] in order.
	var summaryParts []string
	for i, cell := range cells {
		if consumed[i] {
			continue
		}
		val := strings.TrimSpace(cell)
		if val == "" {
			continue
		}
		key := ""
		if i < len(headers) {
			key = strings.TrimSpace(headers[i])
		}
		if key == "" {
			key = fmt.Sprintf("col_%d", i+1)
		}
		pr.Fields[key] = val
		if len(summaryParts) < 4 {
			summaryParts = append(summaryParts, key+"="+val)
		}
	}

	if pr.Message == "" && len(summaryParts) > 0 {
		pr.Message = strings.Join(summaryParts, " ")
	}

	return pr, true
}

// DetectDelimitedFormat detects whether sampled lines (and optional filename) represent CSV or TSV.
func DetectDelimitedFormat(sampleLines []string, filename string) (format string, comma rune, headers []string, ok bool) {
	nonEmpty := make([]string, 0, len(sampleLines))
	for _, l := range sampleLines {
		if strings.TrimSpace(l) != "" {
			nonEmpty = append(nonEmpty, l)
			if len(nonEmpty) >= 10 {
				break
			}
		}
	}
	if len(nonEmpty) == 0 {
		return "", 0, nil, false
	}

	first := strings.TrimSpace(strings.TrimPrefix(nonEmpty[0], "\ufeff"))
	if strings.HasPrefix(first, "{") || strings.HasPrefix(first, "<") {
		return "", 0, nil, false
	}

	ext := strings.ToLower(filepath.Ext(filename))
	switch ext {
	case ".csv":
		hdrs, hdrOK := ParseCSVHeader(nonEmpty[0], ',')
		if !hdrOK {
			return "", 0, nil, false
		}
		return FormatCSV, ',', hdrs, true
	case ".tsv":
		hdrs, hdrOK := ParseCSVHeader(nonEmpty[0], '\t')
		if !hdrOK {
			return "", 0, nil, false
		}
		return FormatTSV, '\t', hdrs, true
	}

	// Content sniffing for files without .csv/.tsv extension requires at least header + 1 data row.
	if len(nonEmpty) < 2 {
		return "", 0, nil, false
	}
	if IsAccessLogLine(first) {
		return "", 0, nil, false
	}
	det := NewTimestampDetector(time.Time{})
	if _, _, _, _, hasTS := det.ExtractLeadingTimestamp(first); hasTS {
		return "", 0, nil, false
	}

	for _, cand := range []struct {
		comma  rune
		format string
	}{
		{'\t', FormatTSV},
		{',', FormatCSV},
	} {
		hdrs, hdrOK := ParseCSVHeader(nonEmpty[0], cand.comma)
		if !hdrOK || !looksLikeHeaderRow(hdrs) {
			continue
		}
		consistent := true
		for _, rowLine := range nonEmpty[1:] {
			cells, rowOK := readSingleCSVLine(rowLine, cand.comma)
			if !rowOK || len(cells) != len(hdrs) {
				consistent = false
				break
			}
		}
		if consistent {
			return cand.format, cand.comma, hdrs, true
		}
	}
	return "", 0, nil, false
}

func isNonTimestampCSVHeader(lh string) bool {
	if strings.HasSuffix(lh, "_id") {
		return true
	}
	switch lh {
	case "id", "pid", "process_id", "port", "bytes", "size", "status",
		"count", "duration", "duration_ms", "latency", "latency_ms":
		return true
	default:
		return false
	}
}

func readSingleCSVLine(line string, comma rune) ([]string, bool) {
	r := csv.NewReader(strings.NewReader(line))
	r.Comma = comma
	r.LazyQuotes = true
	r.FieldsPerRecord = -1
	rec, err := r.Read()
	if err != nil {
		return nil, false
	}
	return rec, true
}

func looksLikeHeaderRow(headers []string) bool {
	if len(headers) < 2 {
		return false
	}
	for _, h := range headers {
		if h == "" || len(h) > 64 {
			return false
		}
		if strings.ContainsAny(h, "={}[]\"") {
			return false
		}
		hasLetter := false
		for _, r := range h {
			if unicode.IsLetter(r) {
				hasLetter = true
				continue
			}
			if unicode.IsDigit(r) || r == '_' || r == '-' || r == '.' || r == '@' || r == ' ' {
				continue
			}
			return false
		}
		if !hasLetter {
			return false
		}
	}
	return true
}
