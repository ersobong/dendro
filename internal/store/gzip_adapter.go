package store

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

// DefaultMaxGzipBytes is the default per-file uncompressed cap (256 MiB)
// enforced during transparent gzip spooling to guard against decompression bombs.
const DefaultMaxGzipBytes int64 = 256 << 20

// maxGzipBytes is the active per-file decompression cap; overridden in tests.
var maxGzipBytes = DefaultMaxGzipBytes

var (
	gzipMagic            = []byte{0x1f, 0x8b}
	errGzipBinaryContent = errors.New("gzip stream contains binary content")
)

// hasFileMagicPrefix reports whether the file at path begins with the exact magic bytes.
func hasFileMagicPrefix(path string, magic []byte) bool {
	if len(magic) == 0 {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, len(magic))
	n, err := f.ReadAt(buf, 0)
	if n < len(magic) || (err != nil && err != io.EOF) {
		return false
	}
	return bytes.Equal(buf, magic)
}

// isGzipFile reports whether f begins with the 2-byte gzip magic header (0x1f 0x8b).
func isGzipFile(f *os.File) bool {
	if f == nil {
		return false
	}
	var magic [2]byte
	n, err := f.ReadAt(magic[:], 0)
	if n < 2 || (err != nil && err != io.EOF) {
		return false
	}
	return bytes.Equal(magic[:], gzipMagic)
}

// isGzipFilePath reports whether the file at path starts with the gzip magic header.
func isGzipFilePath(path string) bool {
	return hasFileMagicPrefix(path, gzipMagic)
}

// stripGzipExt removes a trailing .gz extension (case-insensitive) for inner format detection.
func stripGzipExt(name string) string {
	if len(name) >= 3 && strings.EqualFold(name[len(name)-3:], ".gz") {
		return name[:len(name)-3]
	}
	return name
}

// isBinaryFileHandle reports whether f contains a NUL byte in its first 512 bytes.
func isBinaryFileHandle(f *os.File) bool {
	if f == nil {
		return true
	}
	var buf [512]byte
	n, err := f.ReadAt(buf[:], 0)
	if err != nil && err != io.EOF {
		return true
	}
	return bytes.IndexByte(buf[:n], 0) >= 0
}

// trimIncompleteTrailingUTF8 truncates f back past any incomplete trailing UTF-8
// rune sequence caused by capping a newline-less stream mid-rune.
func trimIncompleteTrailingUTF8(f *os.File, size int64) error {
	if size <= 0 {
		return nil
	}
	readLen := int64(utf8.UTFMax)
	if size < readLen {
		readLen = size
	}
	var buf [utf8.UTFMax]byte
	tail := buf[:readLen]
	n, err := f.ReadAt(tail, size-readLen)
	if err != nil && err != io.EOF {
		return err
	}
	tail = tail[:n]
	for i := len(tail) - 1; i >= 0; i-- {
		if utf8.RuneStart(tail[i]) {
			if !utf8.FullRune(tail[i:]) {
				if trimTo := size - int64(len(tail)-i); trimTo > 0 {
					return f.Truncate(trimTo)
				}
			}
			break
		}
	}
	return nil
}

// spoolGzipToTemp transparently decompresses src (supporting multi-stream gzip)
// into a private temporary file bounded by maxBytes. Truncated or corrupt streams
// salvage any valid decompressed bytes with non-fatal warnings.
func spoolGzipToTemp(src *os.File, maxBytes int64) (tmp *os.File, tmpPath string, warnings []string, err error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxGzipBytes
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return nil, "", nil, err
	}

	gz, err := gzip.NewReader(src)
	if err != nil {
		return nil, "", []string{fmt.Sprintf("gzip stream corrupt or unreadable (%v); 0 bytes salvaged", err)}, nil
	}
	defer gz.Close()
	gz.Multistream(true)

	tmp, err = os.CreateTemp("", "dendro-gz-*")
	if err != nil {
		return nil, "", nil, err
	}
	tmpPath = tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}

	buf := make([]byte, 32*1024)
	var written int64
	lastNewlinePos := int64(-1)
	finished := false

	for written < maxBytes {
		toRead := len(buf)
		if rem := maxBytes - written; rem < int64(toRead) {
			toRead = int(rem)
		}
		n, readErr := gz.Read(buf[:toRead])
		if n > 0 {
			// Fail fast on binary payloads before spooling up to maxBytes.
			if written < 512 {
				checkEnd := n
				if rem := int(512 - written); rem < checkEnd {
					checkEnd = rem
				}
				if bytes.IndexByte(buf[:checkEnd], 0) >= 0 {
					cleanup()
					return nil, "", nil, errGzipBinaryContent
				}
			}
			if _, wErr := tmp.Write(buf[:n]); wErr != nil {
				cleanup()
				return nil, "", nil, wErr
			}
			if idx := bytes.LastIndexByte(buf[:n], '\n'); idx >= 0 {
				lastNewlinePos = written + int64(idx) + 1
			}
			written += int64(n)
		}
		if readErr == io.EOF {
			finished = true
			break
		}
		if readErr != nil {
			if written == 0 {
				cleanup()
				return nil, "", []string{fmt.Sprintf("gzip stream corrupt or unreadable (%v); 0 bytes salvaged", readErr)}, nil
			}
			warnings = append(warnings, fmt.Sprintf("gzip stream truncated or corrupt (%v); salvaged partial content", readErr))
			finished = true
			break
		}
	}

	if written == maxBytes && !finished {
		var probe [1]byte
		pn, pErr := io.ReadFull(gz, probe[:])
		if pn > 0 {
			if lastNewlinePos > 0 && lastNewlinePos < written {
				if tErr := tmp.Truncate(lastNewlinePos); tErr != nil {
					cleanup()
					return nil, "", nil, tErr
				}
			} else if lastNewlinePos <= 0 {
				if tErr := trimIncompleteTrailingUTF8(tmp, written); tErr != nil {
					cleanup()
					return nil, "", nil, tErr
				}
			}
			warnings = append(warnings, fmt.Sprintf("gzip decompression capped at %d bytes; remaining content truncated", maxBytes))
		} else if pErr != nil && pErr != io.EOF {
			warnings = append(warnings, fmt.Sprintf("gzip stream truncated or corrupt (%v); salvaged partial content", pErr))
		}
	}

	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		cleanup()
		return nil, "", nil, err
	}
	return tmp, tmpPath, warnings, nil
}
