package schema

import (
	"fmt"
	"sort"
	"time"

	"github.com/ersobong/dendro/internal/parser"
	"github.com/ersobong/dendro/internal/store"
)

func truncateSample(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return string(runes[:maxLen])
	}
	return string(runes[:maxLen-3]) + "..."
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func topSamples(distinct map[string]struct{}, limit int) []string {
	vals := make([]string, 0, len(distinct))
	for v := range distinct {
		vals = append(vals, v)
	}
	sort.Strings(vals)
	if len(vals) > limit {
		vals = vals[:limit]
	}
	for i := range vals {
		vals[i] = truncateSample(vals[i], 80)
	}
	return vals
}

func sortedKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func profileCanonicalFields(records []store.LogRecord) []FieldProfile {
	out := []FieldProfile{}
	if len(records) == 0 {
		return out
	}
	specs := []struct {
		name, typ, sem, meaning, evidence string
		extract                           func(parser.ParsedRecord) (string, bool)
	}{
		{"timestamp", "timestamp", "timestamp", "Normalized UTC event timestamp", "Parsed from log record timestamp", func(r parser.ParsedRecord) (string, bool) {
			if !r.HasTimestamp {
				return "", false
			}
			return r.Timestamp.UTC().Format(time.RFC3339), true
		}},
		{"severity", "severity", "severity", "Normalized log severity level", "Detected from log level or PRI field", func(r parser.ParsedRecord) (string, bool) {
			if r.Severity == "" || r.Severity == parser.SeverityUnknown {
				return "", false
			}
			return string(r.Severity), true
		}},
		{"host", "string", "hostname", "Source host or node identifier", "Extracted from syslog header or JSON host field", func(r parser.ParsedRecord) (string, bool) {
			return r.Host, r.Host != ""
		}},
		{"service", "string", "service_name", "Originating service, application, or logger name", "Extracted from syslog tag or JSON service field", func(r parser.ParsedRecord) (string, bool) {
			return r.Service, r.Service != ""
		}},
		{"pid", "integer", "process_id", "Operating system process identifier", "Extracted from syslog procid/tag or JSON pid field", func(r parser.ParsedRecord) (string, bool) {
			return r.PID, r.PID != ""
		}},
		{"message", "string", "log_message", "Primary human-readable log message body", "Extracted from message payload", func(r parser.ParsedRecord) (string, bool) {
			return r.Message, r.Message != ""
		}},
	}
	for _, sp := range specs {
		cnt := 0
		distinct := map[string]struct{}{}
		sources := map[string]struct{}{}
		pidAllInt := true
		for _, rec := range records {
			v, ok := sp.extract(rec.Record)
			if !ok {
				continue
			}
			cnt++
			if sp.name == "pid" && !allDigits(v) {
				pidAllInt = false
			}
			distinct[v] = struct{}{}
			if rec.Record.Format != "" {
				sources[rec.Record.Format] = struct{}{}
			}
		}
		if cnt == 0 {
			continue
		}
		typ := sp.typ
		if sp.name == "pid" && !pidAllInt {
			typ = "string"
		}
		out = append(out, FieldProfile{
			Name:            sp.name,
			Category:        "canonical",
			Sources:         sortedKeys(sources),
			PresenceCount:   cnt,
			PresenceRatio:   float64(cnt) / float64(len(records)),
			InferredType:    typ,
			DistinctCount:   len(distinct),
			SampleValues:    topSamples(distinct, 5),
			InferredMeaning: sp.meaning,
			SemanticType:    sp.sem,
			Confidence:      "high",
			Evidence:        sp.evidence,
			InferredBy:      "deterministic",
		})
	}
	return out
}

func profileDynamicFields(records []store.LogRecord) []FieldProfile {
	out := []FieldProfile{}
	if len(records) == 0 {
		return out
	}
	type agg struct {
		count    int
		values   []string
		distinct map[string]struct{}
		sources  map[string]struct{}
	}
	byKey := map[string]*agg{}
	for _, rec := range records {
		for k, v := range rec.Record.Fields {
			if v == nil {
				continue
			}
			a, ok := byKey[k]
			if !ok {
				a = &agg{distinct: map[string]struct{}{}, sources: map[string]struct{}{}}
				byKey[k] = a
			}
			a.count++
			s := fmt.Sprint(v)
			a.values = append(a.values, s)
			a.distinct[s] = struct{}{}
			if rec.Record.Format != "" {
				a.sources[rec.Record.Format] = struct{}{}
			}
		}
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		a := byKey[k]
		typ := inferFieldType(k, a.values, len(a.distinct))
		meaning, semType, conf, evidence := heuristicGuess(k, typ)
		out = append(out, FieldProfile{
			Name:            k,
			Category:        "dynamic",
			Sources:         sortedKeys(a.sources),
			PresenceCount:   a.count,
			PresenceRatio:   float64(a.count) / float64(len(records)),
			InferredType:    typ,
			DistinctCount:   len(a.distinct),
			SampleValues:    topSamples(a.distinct, 5),
			InferredMeaning: meaning,
			SemanticType:    semType,
			Confidence:      conf,
			Evidence:        evidence,
			InferredBy:      "deterministic",
		})
	}
	return out
}
