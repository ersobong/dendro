package parser

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

var (
	jsonTimestampPriority = []string{"timestamp", "@timestamp", "ts", "time", "date", "datetime", "logged_at"}
	jsonSeverityPriority  = []string{"level", "severity", "lvl", "log.level", "loglevel"}
	jsonHostPriority      = []string{"host", "hostname", "node", "server", "host.name"}
	jsonServicePriority   = []string{"service", "app", "application", "logger", "component", "program", "service.name"}
	jsonPIDPriority       = []string{"pid", "procid", "process_id", "process.pid"}
	jsonMessagePriority   = []string{"message", "msg", "log", "text", "body"}
)

// ParseJSONL parses a single JSON/JSONL line into a ParsedRecord.
// Returns (_, false) if the line is not a valid single JSON object.
func ParseJSONL(line string, det *TimestampDetector) (ParsedRecord, bool) {
	if det == nil {
		det = NewTimestampDetector(time.Time{})
	}
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	var raw map[string]any
	if err := dec.Decode(&raw); err != nil || raw == nil {
		return ParsedRecord{}, false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return ParsedRecord{}, false
	}

	flat := make(map[string]any)
	flattenMap(raw, "", 0, flat)

	// Build deterministic lowercase -> original key lookup (sorted keys).
	keys := make([]string, 0, len(flat))
	for k := range flat {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	lowerToKey := make(map[string]string, len(keys))
	for _, k := range keys {
		lk := strings.ToLower(k)
		if _, exists := lowerToKey[lk]; !exists {
			lowerToKey[lk] = k
		}
	}

	consumed := make(map[string]bool)
	pr := ParsedRecord{
		Format:   FormatJSONL,
		Severity: SeverityUnknown,
	}

	// 1. Canonical Timestamp (deterministic priority).
	for _, syn := range jsonTimestampPriority {
		if k, ok := lowerToKey[syn]; ok {
			if t, layout, rawStr, parsed := det.ParseValue(flat[k]); parsed {
				pr.Timestamp = t
				pr.TimestampLayout = layout
				pr.RawTimestamp = rawStr
				pr.HasTimestamp = true
				consumed[k] = true
				break
			}
		}
	}

	// 2. Canonical Severity (explicit severity keys take priority over "status").
	for _, syn := range jsonSeverityPriority {
		if k, ok := lowerToKey[syn]; ok {
			if s, ok := flat[k].(string); ok {
				if sev := NormalizeSeverity(s); sev != SeverityUnknown {
					pr.Severity = sev
					consumed[k] = true
					break
				}
			}
		}
	}
	if pr.Severity == SeverityUnknown {
		if k, ok := lowerToKey["status"]; ok {
			if s, ok := flat[k].(string); ok {
				if sev := NormalizeSeverity(s); sev != SeverityUnknown {
					pr.Severity = sev
					consumed[k] = true
				}
			}
		}
	}

	// 3. Canonical Host, Service, PID, Message (deterministic priority).
	for _, syn := range jsonHostPriority {
		if k, ok := lowerToKey[syn]; ok {
			if h, ok := flat[k].(string); ok && h != "" {
				pr.Host = h
				consumed[k] = true
				break
			}
		}
	}
	for _, syn := range jsonServicePriority {
		if k, ok := lowerToKey[syn]; ok {
			if svc, ok := flat[k].(string); ok && svc != "" {
				pr.Service = svc
				consumed[k] = true
				break
			}
		}
	}
	for _, syn := range jsonPIDPriority {
		if k, ok := lowerToKey[syn]; ok {
			if p := stringifyScalar(flat[k]); p != "" {
				pr.PID = p
				consumed[k] = true
				break
			}
		}
	}
	for _, syn := range jsonMessagePriority {
		if k, ok := lowerToKey[syn]; ok {
			if m, ok := flat[k].(string); ok {
				pr.Message = m
				consumed[k] = true
				break
			}
		}
	}

	fields := make(map[string]any)
	for _, k := range keys {
		if consumed[k] {
			continue
		}
		fields[k] = convertValue(flat[k])
	}
	pr.Fields = fields
	return pr, true
}

func stringifyScalar(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case json.Number:
		return t.String()
	case int, int64, float64:
		return fmt.Sprintf("%v", t)
	default:
		return ""
	}
}

func flattenMap(src map[string]any, prefix string, depth int, dst map[string]any) {
	keys := make([]string, 0, len(src))
	for k := range src {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	for _, k := range keys {
		v := src[k]
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		if nested, ok := v.(map[string]any); ok && depth < 5 {
			flattenMap(nested, key, depth+1, dst)
		} else {
			dst[key] = v
		}
	}
}

func convertValue(v any) any {
	switch val := v.(type) {
	case json.Number:
		if i, err := val.Int64(); err == nil {
			return i
		}
		if f, err := val.Float64(); err == nil {
			return f
		}
		return val.String()
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = convertValue(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			out[k] = convertValue(item)
		}
		return out
	default:
		return v
	}
}
