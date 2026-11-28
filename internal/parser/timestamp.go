package parser

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type tsMatcher struct {
	name    string
	regex   *regexp.Regexp
	layouts []string
	noYear  bool
	isEpoch bool
}

var leadingMatchers = []tsMatcher{
	{
		name:  "rfc3339",
		regex: regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:[.,]\d+)?(?:Z|[+-]\d{2}:?\d{2})?)`),
		layouts: []string{
			time.RFC3339Nano,
			"2006-01-02T15:04:05.999999999Z0700",
			"2006-01-02T15:04:05.999999999",
			"2006-01-02T15:04:05",
		},
	},
	{
		name:  "iso8601_space",
		regex: regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}(?:[.,]\d+)?(?:\s*(?:Z|[+-]\d{2}:?\d{2}))?)`),
		layouts: []string{
			"2006-01-02 15:04:05.999999999Z07:00",
			"2006-01-02 15:04:05.999999999Z0700",
			"2006-01-02 15:04:05.999999999 Z07:00",
			"2006-01-02 15:04:05.999999999 -0700",
			"2006-01-02 15:04:05.999999999",
			"2006-01-02 15:04:05",
		},
	},
	{
		name:    "slash_datetime",
		regex:   regexp.MustCompile(`^(\d{4}/\d{2}/\d{2}\s+\d{2}:\d{2}:\d{2}(?:\.\d+)?)`),
		layouts: []string{"2006/01/02 15:04:05.999999999", "2006/01/02 15:04:05"},
	},
	{
		name:    "rfc3164",
		regex:   regexp.MustCompile(`^([A-Z][a-z]{2}\s+\d{1,2}\s+\d{2}:\d{2}:\d{2})`),
		layouts: []string{time.Stamp, "Jan 02 15:04:05"},
		noYear:  true,
	},
	{
		name:    "apache_clf",
		regex:   regexp.MustCompile(`^(\d{2}/[A-Z][a-z]{2}/\d{4}:\d{2}:\d{2}:\d{2}\s+[+-]\d{4})`),
		layouts: []string{"02/Jan/2006:15:04:05 -0700"},
	},
	{
		name:  "rfc1123z",
		regex: regexp.MustCompile(`^([A-Z][a-z]{2},\s+\d{1,2}\s+[A-Z][a-z]{2}\s+\d{4}\s+\d{2}:\d{2}:\d{2}\s+(?:[+-]\d{4}|[A-Z]{2,4}))`),
		layouts: []string{
			time.RFC1123Z,
			time.RFC1123,
			"Mon, 2 Jan 2006 15:04:05 -0700",
			"Mon, 2 Jan 2006 15:04:05 MST",
		},
	},
	{
		name:    "unix_epoch",
		regex:   regexp.MustCompile(`^(\d{10,19}(?:\.\d+)?)(?:\s|$)`),
		isEpoch: true,
	},
}

// TimestampDetector auto-detects and normalizes timestamps to UTC, caching the
// most recently matched layout per file for O(1) fast-path parsing.
//
// TimestampDetector is not safe for concurrent use across multiple goroutines;
// create one instance per file or goroutine.
type TimestampDetector struct {
	RefTime      time.Time
	lastMatcher  int
	hasLastMatch bool
}

// NewTimestampDetector creates a detector with reference time for RFC 3164 year inference.
func NewTimestampDetector(refTime time.Time) *TimestampDetector {
	if refTime.IsZero() {
		refTime = time.Now().UTC()
	}
	return &TimestampDetector{
		RefTime:     refTime.UTC(),
		lastMatcher: -1,
	}
}

// ParseValue parses a standalone timestamp value (string, json.Number, or numeric epoch).
func (td *TimestampDetector) ParseValue(val any) (ts time.Time, layout string, raw string, ok bool) {
	switch v := val.(type) {
	case int:
		return td.parseInt64Epoch(int64(v), strconv.Itoa(v))
	case int64:
		return td.parseInt64Epoch(v, strconv.FormatInt(v, 10))
	case uint64:
		if v <= math.MaxInt64 {
			return td.parseInt64Epoch(int64(v), strconv.FormatUint(v, 10))
		}
		return td.parseFloatEpoch(float64(v), strconv.FormatUint(v, 10))
	case float32:
		return td.parseFloatEpoch(float64(v), strconv.FormatFloat(float64(v), 'f', -1, 32))
	case float64:
		return td.parseFloatEpoch(v, strconv.FormatFloat(v, 'f', -1, 64))
	case json.Number:
		s := strings.TrimSpace(v.String())
		if i, err := v.Int64(); err == nil {
			return td.parseInt64Epoch(i, s)
		}
		if t, l, r, ok := td.parseDecimalEpochString(s); ok {
			return t, l, r, true
		}
		return time.Time{}, "", "", false
	case string:
		s := strings.TrimSpace(v)
		if s == "" || s == "-" {
			return time.Time{}, "", "", false
		}
		if t, l, r, ok := td.parseDecimalEpochString(s); ok {
			return t, l, r, true
		}
		// Fast path using cached matcher.
		if td.hasLastMatch && td.lastMatcher >= 0 && td.lastMatcher < len(leadingMatchers) {
			m := leadingMatchers[td.lastMatcher]
			if !m.isEpoch {
				if parsed, ok := td.tryParseStringWithLayouts(s, m); ok {
					return parsed, m.name, s, true
				}
			}
		}
		for idx, m := range leadingMatchers {
			if m.isEpoch || (td.hasLastMatch && idx == td.lastMatcher) {
				continue
			}
			if parsed, ok := td.tryParseStringWithLayouts(s, m); ok {
				td.lastMatcher = idx
				td.hasLastMatch = true
				return parsed, m.name, s, true
			}
		}
	}
	return time.Time{}, "", "", false
}

// ExtractLeadingTimestamp detects and strips a leading timestamp from a log line.
func (td *TimestampDetector) ExtractLeadingTimestamp(line string) (ts time.Time, layout string, raw string, rest string, ok bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return time.Time{}, "", "", "", false
	}

	// Fast path: try cached matcher first.
	if td.hasLastMatch && td.lastMatcher >= 0 && td.lastMatcher < len(leadingMatchers) {
		if t, l, r, rem, matched := td.tryMatcher(td.lastMatcher, trimmed); matched {
			return t, l, r, rem, true
		}
	}

	for idx := range leadingMatchers {
		if td.hasLastMatch && idx == td.lastMatcher {
			continue
		}
		if t, l, r, rem, matched := td.tryMatcher(idx, trimmed); matched {
			td.lastMatcher = idx
			td.hasLastMatch = true
			return t, l, r, rem, true
		}
	}

	return time.Time{}, "", "", "", false
}

func (td *TimestampDetector) tryMatcher(idx int, trimmed string) (ts time.Time, layout string, raw string, rest string, ok bool) {
	m := leadingMatchers[idx]
	loc := m.regex.FindStringSubmatchIndex(trimmed)
	if loc == nil {
		return time.Time{}, "", "", "", false
	}
	raw = trimmed[loc[2]:loc[3]]
	rest = strings.TrimSpace(trimmed[loc[3]:])

	if m.isEpoch {
		if t, l, _, parsedOK := td.parseDecimalEpochString(raw); parsedOK {
			return t, l, raw, rest, true
		}
		return time.Time{}, "", "", "", false
	}

	parsed, parsedOK := td.tryParseStringWithLayouts(raw, m)
	if !parsedOK {
		return time.Time{}, "", "", "", false
	}
	return parsed, m.name, raw, rest, true
}

func (td *TimestampDetector) tryParseStringWithLayouts(raw string, m tsMatcher) (time.Time, bool) {
	for _, lay := range m.layouts {
		if t, err := time.Parse(lay, raw); err == nil {
			if m.noYear {
				t = td.applyReferenceYear(t)
			}
			return t.UTC(), true
		}
	}
	if strings.ContainsRune(raw, ',') && m.name != "rfc1123z" {
		normalized := strings.ReplaceAll(raw, ",", ".")
		for _, lay := range m.layouts {
			if t, err := time.Parse(lay, normalized); err == nil {
				if m.noYear {
					t = td.applyReferenceYear(t)
				}
				return t.UTC(), true
			}
		}
	}
	return time.Time{}, false
}

func (td *TimestampDetector) applyReferenceYear(t time.Time) time.Time {
	year := td.RefTime.Year()
	if t.Month() == time.February && t.Day() == 29 {
		// Find the closest valid leap year to RefTime (checking year-4..year+4).
		best := time.Time{}
		bestDiff := time.Duration(math.MaxInt64)
		for y := year - 4; y <= year+4; y++ {
			cand := time.Date(y, time.February, 29, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
			if cand.Month() != time.February || cand.Day() != 29 {
				continue
			}
			diff := cand.Sub(td.RefTime)
			if diff < 0 {
				diff = -diff
			}
			if diff < bestDiff {
				bestDiff = diff
				best = cand
			}
		}
		if !best.IsZero() {
			return best
		}
	}

	candidate := time.Date(year, t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
	if candidate.Sub(td.RefTime) > 180*24*time.Hour {
		candidate = candidate.AddDate(-1, 0, 0)
	} else if td.RefTime.Sub(candidate) > 180*24*time.Hour {
		candidate = candidate.AddDate(1, 0, 0)
	}
	return candidate
}

// parseDecimalEpochString parses integer or fractional Unix epoch strings with
// at least 10 ASCII digits in the integer part, preserving full nanosecond precision.
func (td *TimestampDetector) parseDecimalEpochString(s string) (time.Time, string, string, bool) {
	intPart := s
	fracPart := ""
	if dot := strings.IndexByte(s, '.'); dot != -1 {
		intPart = s[:dot]
		fracPart = s[dot+1:]
		if fracPart == "" || !allASCIIDigits(fracPart) {
			return time.Time{}, "", "", false
		}
	}
	if len(intPart) < 10 || len(intPart) > 19 || !allASCIIDigits(intPart) {
		return time.Time{}, "", "", false
	}
	v, err := strconv.ParseInt(intPart, 10, 64)
	if err != nil || v <= 0 {
		return time.Time{}, "", "", false
	}
	if fracPart == "" {
		return td.parseInt64Epoch(v, s)
	}
	// Fractional seconds: pad or truncate fracPart to 9 digits (nanoseconds).
	if len(fracPart) > 9 {
		fracPart = fracPart[:9]
	} else {
		fracPart += strings.Repeat("0", 9-len(fracPart))
	}
	nsec, err := strconv.ParseInt(fracPart, 10, 64)
	if err != nil {
		return time.Time{}, "", "", false
	}
	return time.Unix(v, nsec).UTC(), "unix_s", s, true
}

func allASCIIDigits(s string) bool {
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

func (td *TimestampDetector) parseInt64Epoch(v int64, raw string) (time.Time, string, string, bool) {
	if v <= 0 {
		return time.Time{}, "", "", false
	}
	switch {
	case v >= 1_000_000_000_000_000_000: // 19 digits: nanoseconds
		return time.Unix(0, v).UTC(), "unix_ns", raw, true
	case v >= 1_000_000_000_000_000: // 16 digits: microseconds
		return time.Unix(0, v*int64(time.Microsecond)).UTC(), "unix_us", raw, true
	case v >= 1_000_000_000_000: // 13 digits: milliseconds
		return time.Unix(0, v*int64(time.Millisecond)).UTC(), "unix_ms", raw, true
	default: // seconds
		return time.Unix(v, 0).UTC(), "unix_s", raw, true
	}
}

func (td *TimestampDetector) parseFloatEpoch(f float64, raw string) (time.Time, string, string, bool) {
	if f <= 0 || math.IsNaN(f) || math.IsInf(f, 0) || f >= float64(math.MaxInt64) {
		return time.Time{}, "", "", false
	}
	if f >= 1e12 {
		return td.parseInt64Epoch(int64(f), raw)
	}
	sec, frac := math.Modf(f)
	nsec := int64(math.Round(frac * 1e9))
	return time.Unix(int64(sec), nsec).UTC(), "unix_s", raw, true
}
