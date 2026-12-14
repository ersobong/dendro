package store

import (
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"time"

	"github.com/ersobong/dendro/internal/evtx"
	"github.com/ersobong/dendro/internal/parser"
)

// isEVTXFile reports whether a file begins with the 8-byte EVTX magic header.
func isEVTXFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var buf [8]byte
	if _, err := io.ReadFull(f, buf[:]); err != nil {
		return false
	}
	return evtx.IsEVTXHeader(buf[:])
}

func (s *Store) ingestEVTXFile(idx int, path, relPath string, f *os.File, size int64, opt StoreOptions, rnd *rand.Rand, headKeep, tailCap int, totalLines *int) (FileOverview, error) {
	overview := FileOverview{
		FileID:          uint16(idx),
		Path:            path,
		RelPath:         relPath,
		Format:          parser.FormatEVTX,
		TimestampLayout: time.RFC3339Nano,
		SeverityCounts:  map[parser.Severity]int{},
	}

	var lineNum uint32
	warnings, scanErr := evtx.ScanFile(f, size, func(ref evtx.RecordRef, ev *evtx.Event) error {
		if lineNum == math.MaxUint32 {
			return fmt.Errorf("line number overflow")
		}
		lineNum++
		*totalLines++

		rec := ev.ToParsedRecord()
		rawLine := rec.Message

		entry := CompactEntry{
			FileID:      uint16(idx),
			LineNum:     lineNum,
			ByteOffset:  int64(ref.RecordOffset),
			ByteLen:     ref.RecordSize,
			ChunkOffset: ref.ChunkOffset,
		}

		if rec.HasTimestamp {
			ts := rec.Timestamp.UTC()
			entry.TimestampNano = ts.UnixNano()
			if overview.MinTimestamp.IsZero() || ts.Before(overview.MinTimestamp) {
				overview.MinTimestamp = ts
			}
			if overview.MaxTimestamp.IsZero() || ts.After(overview.MaxTimestamp) {
				overview.MaxTimestamp = ts
			}
		}

		if rec.Severity != "" {
			entry.Severity = rec.Severity
		} else {
			entry.Severity = parser.SeverityUnknown
		}

		s.entries = append(s.entries, entry)
		overview.LineCount++
		overview.SeverityCounts[entry.Severity]++

		if len(s.samples) < opt.MaxSamples {
			s.samples = append(s.samples, LogRecord{
				FileID:   uint16(idx),
				FilePath: path,
				RelPath:  relPath,
				LineNum:  lineNum,
				RawLine:  rawLine,
				Record:   rec,
			})
		} else if tailCap > 0 {
			tailSeen := *totalLines - headKeep
			r := rnd.Intn(tailSeen)
			if r < tailCap {
				s.samples[headKeep+r] = LogRecord{
					FileID:   uint16(idx),
					FilePath: path,
					RelPath:  relPath,
					LineNum:  lineNum,
					RawLine:  rawLine,
					Record:   rec,
				}
			}
		}
		return nil
	})

	if len(warnings) > 0 {
		overview.Warnings = append(overview.Warnings, warnings...)
	}

	if scanErr != nil {
		return overview, scanErr
	}
	return overview, nil
}

func readEVTXEventLocked(f *os.File, entry CompactEntry) (*evtx.Event, error) {
	if entry.ByteOffset < 0 || entry.ByteOffset > math.MaxUint32 {
		return nil, fmt.Errorf("evtx record byte offset %d out of uint32 range", entry.ByteOffset)
	}
	return evtx.ReadRecordAt(f, evtx.RecordRef{
		ChunkOffset:  entry.ChunkOffset,
		RecordOffset: uint32(entry.ByteOffset),
		RecordSize:   entry.ByteLen,
	})
}
