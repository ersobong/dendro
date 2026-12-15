package store

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ersobong/dendro/internal/parser"
)

// CompactEntry holds minimal metadata for a log line.
type CompactEntry struct {
	FileID         uint16
	LineNum        uint32
	ByteOffset     int64
	ByteLen        uint32
	TimestampNano  int64
	Severity       parser.Severity
	IsContinuation bool
	ChunkOffset    int64
}

// FileOverview holds per-file statistics.
type FileOverview struct {
	FileID          uint16
	Path            string
	RelPath         string
	Format          string
	TimestampLayout string
	LineCount       int
	MinTimestamp    time.Time
	MaxTimestamp    time.Time
	SeverityCounts  map[parser.Severity]int
	Warnings        []string `json:"warnings,omitempty"`
	Compressed      bool     `json:"compressed,omitempty"`
}

// LogRecord holds a parsed record and its raw line.
type LogRecord struct {
	FileID   uint16
	FilePath string
	RelPath  string
	LineNum  uint32
	RawLine  string
	Record   parser.ParsedRecord
}

// StoreOptions configures Store creation.
type StoreOptions struct {
	MaxSamples int
}

type csvFileConfig struct {
	enabled    bool
	format     string
	csvComma   rune
	csvHeaders []string
}

// Store holds open files and indexed data.
type Store struct {
	mu            sync.RWMutex
	closed        bool
	files         []*os.File
	tempPaths     []string
	modTimes      []time.Time
	isEVTX        []bool
	csvConfigs    []csvFileConfig
	fileOverviews []FileOverview
	entries       []CompactEntry
	samples       []LogRecord
}

// Files returns a copy of file overviews.
func (s *Store) Files() []FileOverview {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]FileOverview, len(s.fileOverviews))
	copy(out, s.fileOverviews)
	for i, ov := range out {
		if ov.SeverityCounts != nil {
			cloned := make(map[parser.Severity]int, len(ov.SeverityCounts))
			for k, v := range ov.SeverityCounts {
				cloned[k] = v
			}
			out[i].SeverityCounts = cloned
		}
		if ov.Warnings != nil {
			clonedWarnings := make([]string, len(ov.Warnings))
			copy(clonedWarnings, ov.Warnings)
			out[i].Warnings = clonedWarnings
		}
	}
	return out
}

// Entries returns a copy of compact entries.
func (s *Store) Entries() []CompactEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]CompactEntry, len(s.entries))
	copy(out, s.entries)
	return out
}

// Samples returns a copy of sampled records.
func (s *Store) Samples() []LogRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]LogRecord, len(s.samples))
	copy(out, s.samples)
	return out
}

// Close closes all open files and removes any temporary spool files.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	var errs []error
	for _, f := range s.files {
		if f == nil {
			continue
		}
		if err := f.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	for _, p := range s.tempPaths {
		if p == "" {
			continue
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	s.tempPaths = nil
	s.closed = true
	return errors.Join(errs...)
}

type discoveredFile struct {
	path    string
	relPath string
	info    os.FileInfo
	isEVTX  bool
	isGzip  bool
}

// Open creates a Store from rootPath.
func Open(rootPath string, opts ...StoreOptions) (*Store, error) {
	opt := StoreOptions{MaxSamples: 1000}
	if len(opts) > 0 {
		opt = opts[0]
	}
	if opt.MaxSamples <= 0 {
		opt.MaxSamples = 1000
	}

	absRoot, err := filepath.Abs(rootPath)
	if err != nil {
		return nil, err
	}
	fi, err := os.Stat(absRoot)
	if err != nil {
		return nil, err
	}

	var discovered []discoveredFile

	if !fi.IsDir() {
		if !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("not a regular non-binary file: %s", absRoot)
		}
		evtxFile := isEVTXFile(absRoot)
		gzFile := !evtxFile && isGzipFilePath(absRoot)
		if !evtxFile && !gzFile && isBinaryFile(absRoot) {
			return nil, fmt.Errorf("not a regular non-binary file: %s", absRoot)
		}
		discovered = append(discovered, discoveredFile{path: absRoot, relPath: filepath.Base(absRoot), info: fi, isEVTX: evtxFile, isGzip: gzFile})
	} else {
		err = filepath.WalkDir(absRoot, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if path != absRoot && strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasPrefix(d.Name(), ".") {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			evtxFile := isEVTXFile(path)
			gzFile := !evtxFile && isGzipFilePath(path)
			if !evtxFile && !gzFile && (isCompressedExt(d.Name()) || isBinaryFile(path)) {
				return nil
			}
			rel, err := filepath.Rel(absRoot, path)
			if err != nil {
				return err
			}
			discovered = append(discovered, discoveredFile{path: path, relPath: filepath.ToSlash(filepath.Clean(rel)), info: info, isEVTX: evtxFile, isGzip: gzFile})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	if len(discovered) > math.MaxUint16 {
		return nil, fmt.Errorf("too many files: %d", len(discovered))
	}

	sort.Slice(discovered, func(i, j int) bool { return discovered[i].path < discovered[j].path })

	// Initialize store.
	store := &Store{
		fileOverviews: make([]FileOverview, 0, len(discovered)),
		entries:       []CompactEntry{},
		samples:       []LogRecord{},
		files:         make([]*os.File, 0, len(discovered)),
		modTimes:      make([]time.Time, 0, len(discovered)),
		isEVTX:        make([]bool, 0, len(discovered)),
		csvConfigs:    make([]csvFileConfig, 0, len(discovered)),
	}

	rnd := rand.New(rand.NewSource(42))
	headKeep := opt.MaxSamples / 4
	tailCap := opt.MaxSamples - headKeep
	totalLines := 0

	for _, df := range discovered {
		if err := store.indexFile(df, fi.IsDir(), opt, rnd, headKeep, tailCap, &totalLines); err != nil {
			store.Close()
			return nil, err
		}
	}

	return store, nil
}

func (s *Store) indexFile(df discoveredFile, isDir bool, opt StoreOptions, rnd *rand.Rand, headKeep, tailCap int, totalLines *int) error {
	f, err := os.Open(df.path)
	if err != nil {
		return err
	}
	added := false
	defer func() {
		if !added && f != nil {
			_ = f.Close()
		}
	}()

	idx := len(s.fileOverviews)
	if df.isEVTX {
		s.files = append(s.files, f)
		s.modTimes = append(s.modTimes, df.info.ModTime())
		s.isEVTX = append(s.isEVTX, true)
		s.csvConfigs = append(s.csvConfigs, csvFileConfig{})
		s.fileOverviews = append(s.fileOverviews, FileOverview{})
		added = true

		overview, scanErr := s.ingestEVTXFile(idx, df.path, df.relPath, f, df.info.Size(), opt, rnd, headKeep, tailCap, totalLines)
		if scanErr != nil {
			if !isDir {
				return scanErr
			}
			overview.Format = parser.FormatEVTX
			overview.Warnings = append(overview.Warnings, scanErr.Error())
		}
		s.fileOverviews[idx] = overview
		return nil
	}

	compressed := false
	var gzWarnings []string
	logicalPath := df.path

	// Check the open handle as a fallback in case the file changed between discovery and os.Open.
	if df.isGzip || isGzipFile(f) {
		compressed = true
		tmp, tmpPath, warnings, gzErr := spoolGzipToTemp(f, maxGzipBytes)
		_ = f.Close()
		f = nil
		if gzErr != nil {
			if errors.Is(gzErr, errGzipBinaryContent) {
				if isDir {
					return nil
				}
				return fmt.Errorf("not a regular non-binary file: %s", df.path)
			}
			return gzErr
		}
		f = tmp
		if tmpPath != "" {
			s.tempPaths = append(s.tempPaths, tmpPath)
		}
		gzWarnings = warnings
		logicalPath = stripGzipExt(df.path)
	}

	overview := FileOverview{
		FileID:         uint16(idx),
		Path:           df.path,
		RelPath:        df.relPath,
		SeverityCounts: map[parser.Severity]int{},
		Warnings:       gzWarnings,
		Compressed:     compressed,
	}

	s.files = append(s.files, f)
	s.modTimes = append(s.modTimes, df.info.ModTime())
	s.isEVTX = append(s.isEVTX, false)
	s.csvConfigs = append(s.csvConfigs, csvFileConfig{})
	s.fileOverviews = append(s.fileOverviews, overview)
	added = true

	if f == nil {
		return nil
	}

	csvCfg, err := detectDelimitedFileConfig(f, logicalPath)
	if err != nil {
		return err
	}
	s.csvConfigs[idx] = csvCfg

	reader := bufio.NewReaderSize(f, 64*1024)
	var frag []byte
	var lineNum uint32
	var offset int64
	var hasPrevInFile bool
	var lastTimestampNano int64
	var lastSeverity parser.Severity
	headerSkipped := false
	formatCounts := map[string]int{}
	layoutCounts := map[string]int{}
	allFormatCounts := map[string]int{}
	p := parser.NewParser(df.info.ModTime().UTC())

	for {
		part, err := reader.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			frag = append(frag, part...)
			continue
		}
		line := append(frag, part...)
		frag = frag[:0]
		if err != nil && err != io.EOF {
			return err
		}

		if err == io.EOF && len(line) == 0 {
			break
		}

		rawLen := len(line)
		if len(line) > 0 && line[len(line)-1] == '\n' {
			line = line[:len(line)-1]
		}
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}

		if lineNum == math.MaxUint32 {
			return fmt.Errorf("line number overflow")
		}
		lineNum++

		if uint64(len(line)) > math.MaxUint32 {
			return fmt.Errorf("line length overflow")
		}

		offsetBefore := offset
		offset += int64(rawLen)

		lineStr := string(line)
		if csvCfg.enabled {
			if strings.TrimSpace(lineStr) == "" {
				if err == io.EOF {
					break
				}
				continue
			}
			if !headerSkipped {
				headerSkipped = true
				if err == io.EOF {
					break
				}
				continue
			}
		}

		*totalLines++

		var rec parser.ParsedRecord
		if csvCfg.enabled {
			if parsed, ok := p.ParseCSVRow(lineStr, csvCfg.csvHeaders, csvCfg.csvComma, csvCfg.format); ok {
				rec = parsed
			} else {
				rec = p.ParseLine(lineStr)
			}
		} else {
			rec = p.ParseLine(lineStr)
		}
		entry := CompactEntry{FileID: uint16(idx), LineNum: lineNum, ByteOffset: offsetBefore, ByteLen: uint32(len(line)), IsContinuation: rec.IsContinuation}

		if rec.IsContinuation && hasPrevInFile {
			entry.TimestampNano = lastTimestampNano
			entry.Severity = lastSeverity
			// enrich rec
			if entry.TimestampNano != 0 && !rec.HasTimestamp {
				rec.Timestamp = time.Unix(0, entry.TimestampNano).UTC()
				rec.HasTimestamp = true
			}
			if rec.Severity == parser.SeverityUnknown && entry.Severity != "" {
				rec.Severity = entry.Severity
			}
		} else {
			if rec.HasTimestamp {
				entry.TimestampNano = rec.Timestamp.UTC().UnixNano()
			}
			if rec.Severity != "" {
				entry.Severity = rec.Severity
			} else {
				entry.Severity = parser.SeverityUnknown
			}
			hasPrevInFile = true
			lastTimestampNano = entry.TimestampNano
			lastSeverity = entry.Severity
		}

		s.entries = append(s.entries, entry)

		overview.LineCount++
		overview.SeverityCounts[entry.Severity]++

		if rec.HasTimestamp {
			ts := rec.Timestamp.UTC()
			if overview.MinTimestamp.IsZero() || ts.Before(overview.MinTimestamp) {
				overview.MinTimestamp = ts
			}
			if overview.MaxTimestamp.IsZero() || ts.After(overview.MaxTimestamp) {
				overview.MaxTimestamp = ts
			}
		}

		if rec.Format != "" {
			allFormatCounts[rec.Format]++
			if !rec.IsContinuation {
				formatCounts[rec.Format]++
			}
		}

		if !rec.IsContinuation && rec.TimestampLayout != "" {
			layoutCounts[rec.TimestampLayout]++
		}

		// Sampling
		if len(s.samples) < opt.MaxSamples {
			s.samples = append(s.samples, LogRecord{FileID: uint16(idx), FilePath: df.path, RelPath: df.relPath, LineNum: lineNum, RawLine: string(line), Record: rec})
		} else if tailCap > 0 {
			tailSeen := *totalLines - headKeep
			r := rnd.Intn(tailSeen)
			if r < tailCap {
				s.samples[headKeep+r] = LogRecord{FileID: uint16(idx), FilePath: df.path, RelPath: df.relPath, LineNum: lineNum, RawLine: string(line), Record: rec}
			}
		}

		if err == io.EOF {
			break
		}
	}

	overview.Format = dominantKey(formatCounts, allFormatCounts)
	if overview.Format == "" && csvCfg.enabled {
		overview.Format = csvCfg.format
	}
	overview.TimestampLayout = dominantKey(layoutCounts, nil)
	s.fileOverviews[idx] = overview
	return nil
}

func readTextLineLocked(f *os.File, entry CompactEntry) (string, error) {
	if entry.ByteLen == 0 {
		return "", nil
	}
	if uint64(entry.ByteLen) > math.MaxInt32 {
		return "", fmt.Errorf("line byte length %d exceeds max", entry.ByteLen)
	}
	buf := make([]byte, int(entry.ByteLen))
	n, err := f.ReadAt(buf, entry.ByteOffset)
	if err != nil && err != io.EOF {
		return "", err
	}
	if n != int(entry.ByteLen) {
		return "", io.ErrUnexpectedEOF
	}
	return string(buf), nil
}

// ReadRawLine reads the raw line for a CompactEntry.
func (s *Store) ReadRawLine(entry CompactEntry) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return "", errors.New("store closed")
	}
	if int(entry.FileID) >= len(s.files) {
		return "", fmt.Errorf("invalid FileID %d", entry.FileID)
	}
	f := s.files[entry.FileID]
	if f == nil {
		return "", errors.New("no backing file")
	}
	if s.isEVTX[entry.FileID] {
		ev, err := readEVTXEventLocked(f, entry)
		if err != nil {
			return "", err
		}
		return ev.Summary(), nil
	}
	return readTextLineLocked(f, entry)
}

// ReadRecord reads and parses a CompactEntry.
func (s *Store) ReadRecord(entry CompactEntry) (LogRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return LogRecord{}, errors.New("store closed")
	}
	if int(entry.FileID) >= len(s.files) {
		return LogRecord{}, fmt.Errorf("invalid FileID %d", entry.FileID)
	}
	f := s.files[entry.FileID]
	if f == nil {
		return LogRecord{}, errors.New("no backing file")
	}
	ov := s.fileOverviews[entry.FileID]
	if s.isEVTX[entry.FileID] {
		ev, err := readEVTXEventLocked(f, entry)
		if err != nil {
			return LogRecord{}, err
		}
		rec := ev.ToParsedRecord()
		return LogRecord{FileID: entry.FileID, FilePath: ov.Path, RelPath: ov.RelPath, LineNum: entry.LineNum, RawLine: rec.Message, Record: rec}, nil
	}
	raw, err := readTextLineLocked(f, entry)
	if err != nil {
		return LogRecord{}, err
	}
	p := parser.NewParser(s.modTimes[entry.FileID].UTC())
	var rec parser.ParsedRecord
	if cfg := s.csvConfigs[entry.FileID]; cfg.enabled {
		if parsed, ok := p.ParseCSVRow(raw, cfg.csvHeaders, cfg.csvComma, cfg.format); ok {
			rec = parsed
		} else {
			rec = p.ParseLine(raw)
		}
	} else {
		rec = p.ParseLine(raw)
	}
	if entry.IsContinuation {
		if entry.TimestampNano != 0 && !rec.HasTimestamp {
			rec.Timestamp = time.Unix(0, entry.TimestampNano).UTC()
			rec.HasTimestamp = true
		}
		if rec.Severity == parser.SeverityUnknown && entry.Severity != "" {
			rec.Severity = entry.Severity
		}
	}
	return LogRecord{FileID: entry.FileID, FilePath: ov.Path, RelPath: ov.RelPath, LineNum: entry.LineNum, RawLine: raw, Record: rec}, nil
}

func detectDelimitedFileConfig(f *os.File, path string) (csvFileConfig, error) {
	reader := bufio.NewReaderSize(f, 64*1024)
	var sampleLines []string
	var frag []byte
	for len(sampleLines) < 10 {
		part, err := reader.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			frag = append(frag, part...)
			continue
		}
		line := append(frag, part...)
		frag = frag[:0]
		if err != nil && err != io.EOF {
			return csvFileConfig{}, err
		}
		if err == io.EOF && len(line) == 0 {
			break
		}
		trimmed := strings.TrimRight(string(line), "\r\n")
		if strings.TrimSpace(trimmed) != "" {
			sampleLines = append(sampleLines, trimmed)
		}
		if err == io.EOF {
			break
		}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return csvFileConfig{}, err
	}
	if format, comma, headers, ok := parser.DetectDelimitedFormat(sampleLines, path); ok {
		return csvFileConfig{
			enabled:    true,
			format:     format,
			csvComma:   comma,
			csvHeaders: headers,
		}, nil
	}
	return csvFileConfig{}, nil
}

// dominantKey returns the key with highest count, tie-breaking lexicographically.
func dominantKey(counts map[string]int, all map[string]int) string {
	best := ""
	bestCnt := -1
	for k, v := range counts {
		if v > bestCnt || (v == bestCnt && (best == "" || k < best)) {
			best = k
			bestCnt = v
		}
	}
	if bestCnt <= 0 && all != nil {
		for k, v := range all {
			if v > bestCnt || (v == bestCnt && (best == "" || k < best)) {
				best = k
				bestCnt = v
			}
		}
	}
	return best
}

// isCompressedExt reports whether a filename has a compressed extension.
func isCompressedExt(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".gz", ".zip", ".tar", ".tgz", ".bz2", ".xz", ".zst", ".7z", ".tbz2", ".txz":
		return true
	}
	return false
}

// isBinaryFile reports whether a file contains a NUL byte in its first 512 bytes.
func isBinaryFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer f.Close()
	return isBinaryFileHandle(f)
}
