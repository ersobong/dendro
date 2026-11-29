package store

import (
	"regexp"
	"strings"
)

func (s *Store) evalQueryEntry(entry CompactEntry, needRaw, needParsed bool, lowerSubstr string, re *regexp.Regexp, filter QueryFilter, totalMatches, resultCount int) (bool, LogRecord, bool, error) {
	if needRaw {
		raw, err := s.ReadRawLine(entry)
		if err != nil {
			return false, LogRecord{}, false, err
		}
		if lowerSubstr != "" && !strings.Contains(strings.ToLower(raw), lowerSubstr) {
			return false, LogRecord{}, false, nil
		}
		if re != nil && !re.MatchString(raw) {
			return false, LogRecord{}, false, nil
		}
	}
	var rec LogRecord
	if needParsed {
		var err error
		rec, err = s.ReadRecord(entry)
		if err != nil {
			return false, LogRecord{}, false, err
		}
		if !matchesFieldPredicates(rec, filter.FieldEquals, filter.FieldContains) {
			return false, LogRecord{}, false, nil
		}
	}
	shouldAppend := (totalMatches+1) > filter.Offset && resultCount < filter.Limit
	if shouldAppend && !needParsed {
		var err error
		rec, err = s.ReadRecord(entry)
		if err != nil {
			return false, LogRecord{}, false, err
		}
	}
	return true, rec, shouldAppend, nil
}
