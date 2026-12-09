package evtx

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

func (d *binXMLDecoder) readName(cur, end int) (string, int, error) {
	if cur+4 > end {
		return "", cur, fmt.Errorf("truncated nameOffset")
	}
	nameOffsetU32 := binary.LittleEndian.Uint32(d.chunk[cur : cur+4])
	cur += 4
	if uint64(nameOffsetU32)+8 > uint64(len(d.chunk)) {
		return "", cur, fmt.Errorf("invalid nameOffset %d", nameOffsetU32)
	}
	nameOffset := int(nameOffsetU32)
	charCount := int(binary.LittleEndian.Uint16(d.chunk[nameOffset+6 : nameOffset+8]))
	strStart := nameOffset + 8
	byteLen := uint64(charCount) * 2
	if byteLen > uint64(len(d.chunk)-strStart) {
		return "", cur, fmt.Errorf("name at %d exceeds chunk bounds", nameOffset)
	}
	strEnd := strStart + int(byteLen)
	if nameOffset == cur {
		if strEnd > end {
			return "", cur, fmt.Errorf("inline name at %d exceeds bounds", nameOffset)
		}
		cur = strEnd
		if cur+2 <= end && d.chunk[cur] == 0 && d.chunk[cur+1] == 0 {
			cur += 2
		}
	}
	s := strings.ReplaceAll(decodeUTF16LE(d.chunk[strStart:strEnd]), "\x00", "")
	return s, cur, nil
}

func (d *binXMLDecoder) readLenPrefixedUTF16(cur, end int) (string, int, error) {
	if cur+2 > end {
		return "", cur, fmt.Errorf("truncated UTF-16 length")
	}
	charCount := int(binary.LittleEndian.Uint16(d.chunk[cur : cur+2]))
	cur += 2
	byteLen := uint64(charCount) * 2
	if byteLen > uint64(end-cur) {
		return "", cur, fmt.Errorf("UTF-16 data exceeds bounds")
	}
	n := int(byteLen)
	s := strings.ReplaceAll(decodeUTF16LE(d.chunk[cur:cur+n]), "\x00", "")
	return s, cur + n, nil
}

func (d *binXMLDecoder) readValueText(cur, end int) (string, int, error) {
	if cur >= end {
		return "", cur, fmt.Errorf("truncated ValueText type")
	}
	valType := d.chunk[cur]
	cur++
	switch valType {
	case 0x00:
		return "", cur, nil
	case 0x01:
		return d.readLenPrefixedUTF16(cur, end)
	case 0x02:
		if cur+2 > end {
			return "", cur, fmt.Errorf("truncated AnsiString length")
		}
		n := int(binary.LittleEndian.Uint16(d.chunk[cur : cur+2]))
		cur += 2
		if uint64(n) > uint64(end-cur) {
			return "", cur, fmt.Errorf("AnsiString exceeds bounds")
		}
		s := strings.ToValidUTF8(strings.TrimRight(string(d.chunk[cur:cur+n]), "\x00"), "\uFFFD")
		return s, cur + n, nil
	case 0x03, 0x04:
		if cur+1 > end {
			return "", cur, fmt.Errorf("truncated 1-byte ValueText")
		}
		return decodeValue(valType, d.chunk[cur:cur+1]), cur + 1, nil
	case 0x05, 0x06:
		if cur+2 > end {
			return "", cur, fmt.Errorf("truncated 2-byte ValueText")
		}
		return decodeValue(valType, d.chunk[cur:cur+2]), cur + 2, nil
	case 0x07, 0x08, 0x0b, 0x0d, 0x14:
		if cur+4 > end {
			return "", cur, fmt.Errorf("truncated 4-byte ValueText")
		}
		return decodeValue(valType, d.chunk[cur:cur+4]), cur + 4, nil
	case 0x09, 0x0a, 0x0c, 0x11, 0x15:
		if cur+8 > end {
			return "", cur, fmt.Errorf("truncated 8-byte ValueText")
		}
		return decodeValue(valType, d.chunk[cur:cur+8]), cur + 8, nil
	case 0x0f, 0x12:
		if cur+16 > end {
			return "", cur, fmt.Errorf("truncated 16-byte ValueText")
		}
		return decodeValue(valType, d.chunk[cur:cur+16]), cur + 16, nil
	case 0x10:
		sz := 8
		if cur+sz > end {
			sz = 4
		}
		if cur+sz > end {
			return "", cur, fmt.Errorf("truncated SizeT ValueText")
		}
		return decodeValue(valType, d.chunk[cur:cur+sz]), cur + sz, nil
	case 0x13:
		if cur+8 > end {
			return "", cur, fmt.Errorf("truncated SID ValueText")
		}
		sz := 8 + int(d.chunk[cur+1])*4
		if uint64(sz) > uint64(end-cur) {
			return "", cur, fmt.Errorf("SID ValueText exceeds bounds")
		}
		return decodeValue(valType, d.chunk[cur:cur+sz]), cur + sz, nil
	default:
		return "", cur, fmt.Errorf("unsupported ValueText type 0x%02x", valType)
	}
}

func decodeValue(valueType uint8, raw []byte) string {
	if valueType&0x80 != 0 {
		return decodeArrayValue(valueType&0x7f, raw)
	}
	switch valueType {
	case 0x00:
		return ""
	case 0x01:
		return strings.TrimRight(decodeUTF16LE(raw), "\x00")
	case 0x02:
		return strings.ToValidUTF8(strings.TrimRight(string(raw), "\x00"), "\uFFFD")
	case 0x03:
		if len(raw) < 1 {
			return ""
		}
		return strconv.FormatInt(int64(int8(raw[0])), 10)
	case 0x04:
		if len(raw) < 1 {
			return ""
		}
		return strconv.FormatUint(uint64(raw[0]), 10)
	case 0x05:
		if len(raw) < 2 {
			return ""
		}
		return strconv.FormatInt(int64(int16(binary.LittleEndian.Uint16(raw))), 10)
	case 0x06:
		if len(raw) < 2 {
			return ""
		}
		return strconv.FormatUint(uint64(binary.LittleEndian.Uint16(raw)), 10)
	case 0x07:
		if len(raw) < 4 {
			return ""
		}
		return strconv.FormatInt(int64(int32(binary.LittleEndian.Uint32(raw))), 10)
	case 0x08:
		if len(raw) < 4 {
			return ""
		}
		return strconv.FormatUint(uint64(binary.LittleEndian.Uint32(raw)), 10)
	case 0x09:
		if len(raw) < 8 {
			return ""
		}
		return strconv.FormatInt(int64(binary.LittleEndian.Uint64(raw)), 10)
	case 0x0a:
		if len(raw) < 8 {
			return ""
		}
		return strconv.FormatUint(binary.LittleEndian.Uint64(raw), 10)
	case 0x0b:
		if len(raw) < 4 {
			return ""
		}
		return strconv.FormatFloat(float64(math.Float32frombits(binary.LittleEndian.Uint32(raw))), 'g', -1, 32)
	case 0x0c:
		if len(raw) < 8 {
			return ""
		}
		return strconv.FormatFloat(math.Float64frombits(binary.LittleEndian.Uint64(raw)), 'g', -1, 64)
	case 0x0d:
		if len(raw) < 4 {
			return ""
		}
		if binary.LittleEndian.Uint32(raw) != 0 {
			return "true"
		}
		return "false"
	case 0x0e:
		return hex.EncodeToString(raw)
	case 0x0f:
		if len(raw) < 16 {
			return ""
		}
		return fmt.Sprintf("%08x-%04x-%04x-%02x%02x-%02x%02x%02x%02x%02x%02x",
			binary.LittleEndian.Uint32(raw[0:4]),
			binary.LittleEndian.Uint16(raw[4:6]),
			binary.LittleEndian.Uint16(raw[6:8]),
			raw[8], raw[9], raw[10], raw[11], raw[12], raw[13], raw[14], raw[15],
		)
	case 0x10:
		if len(raw) >= 8 {
			return strconv.FormatUint(binary.LittleEndian.Uint64(raw), 10)
		}
		if len(raw) >= 4 {
			return strconv.FormatUint(uint64(binary.LittleEndian.Uint32(raw)), 10)
		}
		return ""
	case 0x11:
		if len(raw) < 8 {
			return ""
		}
		t, ok := FiletimeToTime(binary.LittleEndian.Uint64(raw))
		if !ok {
			return ""
		}
		return t.Format(time.RFC3339Nano)
	case 0x12:
		if len(raw) < 16 {
			return ""
		}
		year := int(binary.LittleEndian.Uint16(raw[0:2]))
		month := time.Month(binary.LittleEndian.Uint16(raw[2:4]))
		day := int(binary.LittleEndian.Uint16(raw[6:8]))
		hour := int(binary.LittleEndian.Uint16(raw[8:10]))
		minute := int(binary.LittleEndian.Uint16(raw[10:12]))
		sec := int(binary.LittleEndian.Uint16(raw[12:14]))
		msec := int(binary.LittleEndian.Uint16(raw[14:16]))
		t := time.Date(year, month, day, hour, minute, sec, msec*1_000_000, time.UTC)
		return t.Format(time.RFC3339Nano)
	case 0x13:
		if len(raw) < 8 {
			return ""
		}
		rev := raw[0]
		subCount := int(raw[1])
		if len(raw) < 8+subCount*4 {
			return ""
		}
		var auth uint64
		for i := 2; i < 8; i++ {
			auth = (auth << 8) | uint64(raw[i])
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "S-%d-%d", rev, auth)
		for i := 0; i < subCount; i++ {
			sub := binary.LittleEndian.Uint32(raw[8+i*4 : 12+i*4])
			fmt.Fprintf(&sb, "-%d", sub)
		}
		return sb.String()
	case 0x14:
		if len(raw) < 4 {
			return ""
		}
		return fmt.Sprintf("0x%x", binary.LittleEndian.Uint32(raw))
	case 0x15:
		if len(raw) < 8 {
			return ""
		}
		return fmt.Sprintf("0x%x", binary.LittleEndian.Uint64(raw))
	case 0x21:
		return hex.EncodeToString(raw)
	default:
		return hex.EncodeToString(raw)
	}
}

func decodeArrayValue(baseType uint8, raw []byte) string {
	switch baseType {
	case 0x01:
		var parts []string
		start := 0
		for i := 0; i+1 < len(raw); i += 2 {
			if raw[i] == 0 && raw[i+1] == 0 {
				parts = append(parts, decodeUTF16LE(raw[start:i]))
				start = i + 2
			}
		}
		if start < len(raw) {
			if s := decodeUTF16LE(raw[start:]); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	case 0x02:
		var parts []string
		start := 0
		for i := 0; i < len(raw); i++ {
			if raw[i] == 0 {
				parts = append(parts, strings.ToValidUTF8(string(raw[start:i]), "\uFFFD"))
				start = i + 1
			}
		}
		if start < len(raw) {
			parts = append(parts, strings.ToValidUTF8(string(raw[start:]), "\uFFFD"))
		}
		return strings.Join(parts, ", ")
	}
	elemSize := fixedTypeSize(baseType)
	if elemSize <= 0 {
		return hex.EncodeToString(raw)
	}
	var parts []string
	for off := 0; off+elemSize <= len(raw); off += elemSize {
		parts = append(parts, decodeValue(baseType, raw[off:off+elemSize]))
	}
	return strings.Join(parts, ", ")
}

func fixedTypeSize(baseType uint8) int {
	switch baseType {
	case 0x03, 0x04:
		return 1
	case 0x05, 0x06:
		return 2
	case 0x07, 0x08, 0x0b, 0x0d, 0x14:
		return 4
	case 0x09, 0x0a, 0x0c, 0x10, 0x11, 0x15:
		return 8
	case 0x0f, 0x12:
		return 16
	default:
		return 0
	}
}

func decodeUTF16LE(b []byte) string {
	n := len(b) / 2
	if n == 0 {
		return ""
	}
	u := make([]uint16, n)
	for i := 0; i < n; i++ {
		u[i] = binary.LittleEndian.Uint16(b[i*2 : i*2+2])
	}
	return string(utf16.Decode(u))
}
