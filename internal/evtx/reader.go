package evtx

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"time"
)

const (
	FileMagic                    = "ElfFile\x00"
	ChunkMagic                   = "ElfChnk\x00"
	FileHeaderSize               = 4096
	ChunkSize                    = 65536
	ChunkHeaderDataOffset        = 512
	RecordMagic           uint32 = 0x00002a2a
)

type RecordRef struct {
	ChunkOffset    int64
	RecordOffset   uint32
	RecordSize     uint32
	EventRecordID  uint64
	WrittenTime    time.Time
	HasWrittenTime bool
}

func IsEVTXHeader(b []byte) bool {
	return len(b) >= 8 && bytes.Equal(b[:8], []byte(FileMagic))
}

func FiletimeToTime(ft uint64) (time.Time, bool) {
	if ft == 0 || ft == 0x7fffffffffffffff || ft == 0xffffffffffffffff {
		return time.Time{}, false
	}
	const ticksPerSec = 10_000_000
	const epochDiff = 11644473600
	secs := ft / ticksPerSec
	if secs > uint64(math.MaxInt64) {
		return time.Time{}, false
	}
	unixSec := int64(secs) - epochDiff
	nsec := int64(ft%ticksPerSec) * 100
	t := time.Unix(unixSec, nsec).UTC()
	if y := t.Year(); y < 1601 || y > 9999 {
		return time.Time{}, false
	}
	return t, true
}

func ScanFile(r io.ReaderAt, size int64, fn func(ref RecordRef, ev *Event) error) (warnings []string, err error) {
	if r == nil {
		return nil, fmt.Errorf("evtx: nil reader")
	}
	if size < FileHeaderSize {
		return nil, fmt.Errorf("evtx: file size %d smaller than header %d", size, FileHeaderSize)
	}
	hdr := make([]byte, FileHeaderSize)
	if n, rerr := readAtFull(r, 0, hdr); rerr != nil && rerr != io.EOF {
		return nil, fmt.Errorf("evtx: read file header: %w", rerr)
	} else if n < 8 {
		return nil, fmt.Errorf("evtx: truncated file header")
	}
	if !IsEVTXHeader(hdr) {
		return nil, fmt.Errorf("evtx: invalid file magic")
	}

	for chunkOffset := int64(FileHeaderSize); chunkOffset < size; chunkOffset += ChunkSize {
		toRead := min(int64(ChunkSize), size-chunkOffset)
		buf := make([]byte, toRead)
		n, rerr := readAtFull(r, chunkOffset, buf)
		if rerr != nil && rerr != io.EOF {
			return warnings, fmt.Errorf("evtx: read chunk at %d: %w", chunkOffset, rerr)
		}
		buf = buf[:n]
		if len(buf) < ChunkHeaderDataOffset {
			warnings = append(warnings, fmt.Sprintf("chunk at offset %d truncated (%d bytes)", chunkOffset, len(buf)))
			continue
		}
		if isAllZero(buf) {
			continue
		}
		if !bytes.Equal(buf[:8], []byte(ChunkMagic)) {
			warnings = append(warnings, fmt.Sprintf("chunk at offset %d invalid magic", chunkOffset))
			continue
		}
		freeSpaceU32 := binary.LittleEndian.Uint32(buf[48:52])
		if uint64(freeSpaceU32) < ChunkHeaderDataOffset {
			warnings = append(warnings, fmt.Sprintf("chunk at offset %d invalid freeSpaceOffset %d", chunkOffset, freeSpaceU32))
			continue
		}
		freeSpaceOffset := len(buf)
		if uint64(freeSpaceU32) > uint64(len(buf)) {
			warnings = append(warnings, fmt.Sprintf("chunk at offset %d freeSpaceOffset %d exceeds chunk length %d", chunkOffset, freeSpaceU32, len(buf)))
		} else {
			freeSpaceOffset = int(freeSpaceU32)
		}

		templates := make(map[uint32]*templateDef)
		pos := ChunkHeaderDataOffset
		for pos+28 <= freeSpaceOffset {
			magic := binary.LittleEndian.Uint32(buf[pos : pos+4])
			recSizeU32 := binary.LittleEndian.Uint32(buf[pos+4 : pos+8])
			if magic != RecordMagic || recSizeU32 < 28 || uint64(recSizeU32) > uint64(freeSpaceOffset-pos) {
				warnings = append(warnings, fmt.Sprintf("corrupt record framing at offset %d", chunkOffset+int64(pos)))
				break
			}
			recSize := int(recSizeU32)
			trailingSize := binary.LittleEndian.Uint32(buf[pos+recSize-4 : pos+recSize])
			if trailingSize != recSizeU32 {
				warnings = append(warnings, fmt.Sprintf("record trailing size mismatch at offset %d", chunkOffset+int64(pos)))
				break
			}
			eventRecordID := binary.LittleEndian.Uint64(buf[pos+8 : pos+16])
			writtenFT := binary.LittleEndian.Uint64(buf[pos+16 : pos+24])
			writtenTime, hasWritten := FiletimeToTime(writtenFT)
			ref := RecordRef{
				ChunkOffset:    chunkOffset,
				RecordOffset:   uint32(pos),
				RecordSize:     recSizeU32,
				EventRecordID:  eventRecordID,
				WrittenTime:    writtenTime,
				HasWrittenTime: hasWritten,
			}
			root, derr := decodeBinXML(buf, pos+24, pos+recSize-4, templates)
			if derr != nil {
				warnings = append(warnings, fmt.Sprintf("binxml decode error at offset %d (record %d): %v", chunkOffset+int64(pos), eventRecordID, derr))
				pos += recSize
				continue
			}
			ev, perr := eventFromXML(root, ref)
			if perr != nil {
				warnings = append(warnings, fmt.Sprintf("event build error at offset %d (record %d): %v", chunkOffset+int64(pos), eventRecordID, perr))
				pos += recSize
				continue
			}
			if fn != nil {
				if cerr := fn(ref, ev); cerr != nil {
					return warnings, cerr
				}
			}
			pos += recSize
		}
	}
	return warnings, nil
}

func ReadRecordAt(r io.ReaderAt, ref RecordRef) (*Event, error) {
	if r == nil {
		return nil, fmt.Errorf("evtx: nil reader")
	}
	if ref.ChunkOffset < FileHeaderSize {
		return nil, fmt.Errorf("evtx: invalid chunk offset %d", ref.ChunkOffset)
	}
	if uint64(ref.RecordOffset) < ChunkHeaderDataOffset {
		return nil, fmt.Errorf("evtx: invalid record offset %d", ref.RecordOffset)
	}
	if ref.RecordSize < 28 || uint64(ref.RecordOffset)+uint64(ref.RecordSize) > ChunkSize {
		return nil, fmt.Errorf("evtx: invalid record size %d at offset %d", ref.RecordSize, ref.RecordOffset)
	}
	buf := make([]byte, ChunkSize)
	n, rerr := readAtFull(r, ref.ChunkOffset, buf)
	if rerr != nil && rerr != io.EOF {
		return nil, fmt.Errorf("evtx: read chunk at %d: %w", ref.ChunkOffset, rerr)
	}
	buf = buf[:n]
	if len(buf) < ChunkHeaderDataOffset {
		return nil, fmt.Errorf("evtx: truncated chunk at %d", ref.ChunkOffset)
	}
	if !bytes.Equal(buf[:8], []byte(ChunkMagic)) {
		return nil, fmt.Errorf("evtx: invalid chunk magic at %d", ref.ChunkOffset)
	}
	if uint64(ref.RecordOffset)+uint64(ref.RecordSize) > uint64(len(buf)) {
		return nil, fmt.Errorf("evtx: record exceeds chunk bounds")
	}
	start := int(ref.RecordOffset)
	end := start + int(ref.RecordSize)
	if binary.LittleEndian.Uint32(buf[start:start+4]) != RecordMagic {
		return nil, fmt.Errorf("evtx: invalid record magic")
	}
	if binary.LittleEndian.Uint32(buf[start+4:start+8]) != ref.RecordSize {
		return nil, fmt.Errorf("evtx: record size header mismatch")
	}
	if binary.LittleEndian.Uint32(buf[end-4:end]) != ref.RecordSize {
		return nil, fmt.Errorf("evtx: record trailing size mismatch")
	}
	if ref.EventRecordID == 0 {
		ref.EventRecordID = binary.LittleEndian.Uint64(buf[start+8 : start+16])
	}
	if !ref.HasWrittenTime {
		ref.WrittenTime, ref.HasWrittenTime = FiletimeToTime(binary.LittleEndian.Uint64(buf[start+16 : start+24]))
	}
	templates := make(map[uint32]*templateDef)
	root, err := decodeBinXML(buf, start+24, end-4, templates)
	if err != nil {
		return nil, fmt.Errorf("evtx: decode binxml: %w", err)
	}
	return eventFromXML(root, ref)
}

func readAtFull(r io.ReaderAt, offset int64, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := r.ReadAt(buf[total:], offset+int64(total))
		total += n
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.EOF
		}
	}
	return total, nil
}

func isAllZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}
