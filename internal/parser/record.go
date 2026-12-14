package parser

import (
	"strings"
	"time"
)

// Format constants identify the detected log format of a record.
const (
	FormatJSONL      = "jsonl"
	FormatSyslog5424 = "syslog_rfc5424"
	FormatSyslog3164 = "syslog_rfc3164"
	FormatAccessLog  = "access_log"
	FormatCSV        = "csv"
	FormatTSV        = "tsv"
	FormatText       = "text"
	FormatUnknown    = "unknown"
	FormatEVTX       = "evtx"
)

// Severity represents a normalized log severity level.
type Severity string

const (
	SeverityTrace   Severity = "TRACE"
	SeverityDebug   Severity = "DEBUG"
	SeverityInfo    Severity = "INFO"
	SeverityWarn    Severity = "WARN"
	SeverityError   Severity = "ERROR"
	SeverityFatal   Severity = "FATAL"
	SeverityUnknown Severity = "UNKNOWN"
)

// NormalizeSeverity maps raw severity strings to canonical Severity values.
func NormalizeSeverity(raw string) Severity {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "trace", "trc":
		return SeverityTrace
	case "debug", "dbg":
		return SeverityDebug
	case "info", "inf", "notice", "informational":
		return SeverityInfo
	case "warn", "warning", "warnin", "wrn":
		return SeverityWarn
	case "error", "err", "errr":
		return SeverityError
	case "fatal", "crit", "critical", "alert", "emerg", "emergency", "panic":
		return SeverityFatal
	default:
		return SeverityUnknown
	}
}

// SeverityFromSyslogPRI extracts facility and canonical severity from a syslog PRI value (0..191).
func SeverityFromSyslogPRI(pri int) (facility int, sev Severity) {
	if pri < 0 || pri > 191 {
		return 0, SeverityUnknown
	}
	facility = pri >> 3
	sevCode := pri & 7
	switch sevCode {
	case 0, 1, 2: // Emergency, Alert, Critical
		return facility, SeverityFatal
	case 3: // Error
		return facility, SeverityError
	case 4: // Warning
		return facility, SeverityWarn
	case 5, 6: // Notice, Informational
		return facility, SeverityInfo
	case 7: // Debug
		return facility, SeverityDebug
	default:
		return facility, SeverityUnknown
	}
}

// ParsedRecord represents a single normalized log entry.
type ParsedRecord struct {
	Format          string
	Timestamp       time.Time
	HasTimestamp    bool
	TimestampLayout string
	RawTimestamp    string
	Severity        Severity
	Host            string
	Service         string
	PID             string
	Message         string
	Fields          map[string]any
	IsContinuation  bool
}

// EnsureFields initializes Fields if it is nil.
func (pr *ParsedRecord) EnsureFields() {
	if pr.Fields == nil {
		pr.Fields = make(map[string]any)
	}
}
