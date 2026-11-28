package parser

import (
	"encoding/json"
	"fmt"
	"strings"
)

var (
	jsonTimestampKeys = map[string]struct{}{
		"timestamp": {}, "@timestamp": {}, "ts": {}, "time": {}, "date": {}, "datetime": {}, "logged_at": {},
	}
	jsonSeverityKeys = map[string]struct{}{
		"level": {}, "severity": {}, "lvl": {}, "log.level": {}, "loglevel": {},
	}
	jsonHostKeys = map[string]struct{}{
		"host": {}, "hostname": {}, "node": {}, "server": {}, "host.name": {},
	}
	jsonServiceKeys = map[string]struct{}{
		"service": {}, "app": {}, "application": {}, "logger": {}, "component": {}, "program": {}, "service.name": {},
	}
	jsonPIDKeys = map[string]struct{}{
		"pid": {}, "procid": {}, "process_id": {}, "process.pid": {},
	}
	jsonMessageKeys = map[string]struct{}{
		"message": {}, "msg": {}, "log": {}, "text": {}, "body": {},
	}
)

// ParseJSONL parses a single JSON/JSONL line into a ParsedRecord.
// Returns (_, false) if the line is not a valid JSON object.
func ParseJSONL(line string, det *TimestampDetector) (ParsedRecord, bool) {
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	var raw map[string]any
	if err := dec.Decode(&raw); err != nil || raw == nil {
		return ParsedRecord{}, false
	}

	flat := make(map[string]any)
	flattenMap(raw, "", 0, flat)

	pr := ParsedRecord{
		Format:   FormatJSONL,
		Severity: SeverityUnknown,
	}
	fields := make(map[string]any)

	for key, val := range flat {
		lkey := strings.ToLower(key)
		switch {
		case hasKey(jsonTimestampKeys, lkey):
			if !pr.HasTimestamp {
				if t, layout, rawStr, ok := det.ParseValue(val); ok {
					pr.Timestamp = t
					pr.TimestampLayout = layout
					pr.RawTimestamp = rawStr
					pr.HasTimestamp = true
					continue
				}
			}
			fields[key] = convertNumber(val)
		case hasKey(jsonSeverityKeys, lkey):
			if s, ok := val.(string); ok {
				if sev := NormalizeSeverity(s); sev != SeverityUnknown {
					pr.Severity = sev
					continue
				}
			}
			fields[key] = convertNumber(val)
		case lkey == "status":
			if s, ok := val.(string); ok {
				if sev := NormalizeSeverity(s); sev != SeverityUnknown {
					pr.Severity = sev
					continue
				}
			}
			fields[key] = convertNumber(val)
		case hasKey(jsonHostKeys, lkey):
			if h, ok := val.(string); ok && pr.Host == "" {
				pr.Host = h
				continue
			}
			fields[key] = convertNumber(val)
		case hasKey(jsonServiceKeys, lkey):
			if svc, ok := val.(string); ok && pr.Service == "" {
				pr.Service = svc
				continue
			}
			fields[key] = convertNumber(val)
		case hasKey(jsonPIDKeys, lkey):
			if p := stringifyScalar(val); p != "" && pr.PID == "" {
				pr.PID = p
				continue
			}
			fields[key] = convertNumber(val)
		case hasKey(jsonMessageKeys, lkey):
			if m, ok := val.(string); ok && pr.Message == "" {
				pr.Message = m
				continue
			}
			fields[key] = convertNumber(val)
		default:
			fields[key] = convertNumber(val)
		}
	}

	pr.Fields = fields
	return pr, true
}

func hasKey(m map[string]struct{}, k string) bool {
	_, ok := m[k]
	return ok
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
	for k, v := range src {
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

func convertNumber(v any) any {
	if num, ok := v.(json.Number); ok {
		if i, err := num.Int64(); err == nil {
			return i
		}
		if f, err := num.Float64(); err == nil {
			return f
		}
		return num.String()
	}
	return v
}
