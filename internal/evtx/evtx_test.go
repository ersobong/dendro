package evtx

import (
	"bytes"
	"encoding/binary"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/ersobong/dendro/internal/parser"
)

// binxmlWriter and helper functions

type binxmlWriter struct {
	base       int
	inTemplate bool
	buf        []byte
}

func (w *binxmlWriter) curOffset() int {
	return w.base + len(w.buf)
}

func (w *binxmlWriter) writeU8(v uint8) {
	w.buf = append(w.buf, v)
}

func (w *binxmlWriter) writeU16(v uint16) {
	var b [2]byte
	binary.LittleEndian.PutUint16(b[:], v)
	w.buf = append(w.buf, b[:]...)
}

func (w *binxmlWriter) writeU32(v uint32) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	w.buf = append(w.buf, b[:]...)
}

func (w *binxmlWriter) patchU32(pos int, v uint32) {
	binary.LittleEndian.PutUint32(w.buf[pos:pos+4], v)
}

func (w *binxmlWriter) writeUTF16(s string) {
	for _, r := range utf16.Encode([]rune(s)) {
		w.writeU16(r)
	}
}

func (w *binxmlWriter) writeInlineName(name string) {
	nameOff := uint32(w.curOffset() + 4)
	w.writeU32(nameOff)
	w.writeU32(0) // nextOffset
	w.writeU16(0) // hash
	runes := utf16.Encode([]rune(name))
	w.writeU16(uint16(len(runes)))
	for _, r := range runes {
		w.writeU16(r)
	}
	w.writeU16(0) // NUL
}

func (w *binxmlWriter) writeFragmentHeader() {
	w.writeU8(0x0f)
	w.writeU8(0x01)
	w.writeU8(0x01)
	w.writeU8(0x00)
}

type testAttr struct {
	name     string
	isSub    bool
	optional bool
	subID    uint16
	valType  uint8
	text     string
}

func (w *binxmlWriter) startElemDep(name string, attrs []testAttr, empty bool, depID uint16) {
	if len(attrs) > 0 {
		w.writeU8(0x41)
	} else {
		w.writeU8(0x01)
	}
	if w.inTemplate {
		w.writeU16(depID)
		w.writeU32(0) // dataSize
	} else {
		w.writeU32(0) // dataSize directly after token byte
	}
	w.writeInlineName(name)
	if len(attrs) > 0 {
		szPos := len(w.buf)
		w.writeU32(0)
		attrStart := len(w.buf)
		for i, a := range attrs {
			if i < len(attrs)-1 {
				w.writeU8(0x46)
			} else {
				w.writeU8(0x06)
			}
			w.writeInlineName(a.name)
			if a.isSub {
				if a.optional {
					w.writeU8(0x0e)
				} else {
					w.writeU8(0x0d)
				}
				w.writeU16(a.subID)
				w.writeU8(a.valType)
			} else {
				w.writeU8(0x05)
				w.writeU8(0x01)
				runes := utf16.Encode([]rune(a.text))
				w.writeU16(uint16(len(runes)))
				for _, r := range runes {
					w.writeU16(r)
				}
			}
		}
		w.patchU32(szPos, uint32(len(w.buf)-attrStart))
	}
	if empty {
		w.writeU8(0x03)
	} else {
		w.writeU8(0x02)
	}
}

func (w *binxmlWriter) startElem(name string, attrs []testAttr, empty bool) {
	w.startElemDep(name, attrs, empty, 0xffff)
}

func (w *binxmlWriter) endElem() {
	w.writeU8(0x04)
}

func (w *binxmlWriter) writeSub(subID uint16, valType uint8, optional bool) {
	if optional {
		w.writeU8(0x0e)
	} else {
		w.writeU8(0x0d)
	}
	w.writeU16(subID)
	w.writeU8(valType)
}

func (w *binxmlWriter) writeTextVal(s string) {
	w.writeU8(0x05)
	w.writeU8(0x01)
	runes := utf16.Encode([]rune(s))
	w.writeU16(uint16(len(runes)))
	for _, r := range runes {
		w.writeU16(r)
	}
}

type subSpec struct {
	valType uint8
	raw     []byte
	binxml  func(base int) []byte
}

func writeTemplateInstance(w *binxmlWriter, tplID uint32, inlineTpl func(tw *binxmlWriter), backRefOffset uint32, subs []subSpec) uint32 {
	w.writeU8(0x0c)
	w.writeU8(0x01) // unknown
	w.writeU32(tplID)
	var tplOff uint32
	if inlineTpl != nil {
		tplOff = uint32(w.curOffset() + 4)
		w.writeU32(tplOff)
		w.writeU32(0) // nextOffset
		// 24-byte header: nextOffset 4 + guid 16
		guid := make([]byte, 16)
		binary.LittleEndian.PutUint32(guid[0:4], tplID)
		w.buf = append(w.buf, guid...)
		dsPos := len(w.buf)
		w.writeU32(0) // dataSize placeholder
		bodyStart := len(w.buf)
		tw := &binxmlWriter{base: w.curOffset(), inTemplate: true}
		inlineTpl(tw)
		w.buf = append(w.buf, tw.buf...)
		w.patchU32(dsPos, uint32(len(w.buf)-bodyStart))
	} else {
		tplOff = backRefOffset
		w.writeU32(tplOff)
	}

	w.writeU32(uint32(len(subs)))
	descPos := make([]int, len(subs))
	for i, s := range subs {
		descPos[i] = len(w.buf)
		w.writeU16(0) // size patched below
		w.writeU8(s.valType)
		w.writeU8(0)
	}
	for i, s := range subs {
		var payload []byte
		if s.binxml != nil {
			payload = s.binxml(w.curOffset())
		} else {
			payload = s.raw
		}
		binary.LittleEndian.PutUint16(w.buf[descPos[i]:descPos[i]+2], uint16(len(payload)))
		w.buf = append(w.buf, payload...)
	}
	return tplOff
}

func encodeUTF16Z(s string) []byte {
	runes := utf16.Encode([]rune(s))
	b := make([]byte, (len(runes)+1)*2)
	for i, r := range runes {
		binary.LittleEndian.PutUint16(b[i*2:i*2+2], r)
	}
	return b
}

func encodeUTF16NoZ(s string) []byte {
	runes := utf16.Encode([]rune(s))
	b := make([]byte, len(runes)*2)
	for i, r := range runes {
		binary.LittleEndian.PutUint16(b[i*2:i*2+2], r)
	}
	return b
}

func encodeUTF16Array(items []string) []byte {
	var b []byte
	for _, it := range items {
		b = append(b, encodeUTF16Z(it)...)
	}
	return b
}

func encodeU32(v uint32) []byte {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	return b[:]
}

func encodeU16(v uint16) []byte {
	var b [2]byte
	binary.LittleEndian.PutUint16(b[:], v)
	return b[:]
}

func encodeU64(v uint64) []byte {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	return b[:]
}

func encodeFiletime(t time.Time) uint64 {
	const epochDiff = 11644473600
	sec := uint64(t.UTC().Unix() + epochDiff)
	nsec := uint64(t.UTC().Nanosecond())
	return sec*10_000_000 + nsec/100
}

func encodeSID(rev uint8, auth uint64, subAuths ...uint32) []byte {
	b := make([]byte, 8+len(subAuths)*4)
	b[0] = rev
	b[1] = uint8(len(subAuths))
	for i := 7; i >= 2; i-- {
		b[i] = uint8(auth & 0xff)
		auth >>= 8
	}
	for i, s := range subAuths {
		binary.LittleEndian.PutUint32(b[8+i*4:12+i*4], s)
	}
	return b
}

func encodeGUID(d1 uint32, d2, d3 uint16, d4 [8]byte) []byte {
	b := make([]byte, 16)
	binary.LittleEndian.PutUint32(b[0:4], d1)
	binary.LittleEndian.PutUint16(b[4:6], d2)
	binary.LittleEndian.PutUint16(b[6:8], d3)
	copy(b[8:16], d4[:])
	return b
}

func encodeSysTime(t time.Time) []byte {
	t = t.UTC()
	b := make([]byte, 16)
	binary.LittleEndian.PutUint16(b[0:2], uint16(t.Year()))
	binary.LittleEndian.PutUint16(b[2:4], uint16(t.Month()))
	binary.LittleEndian.PutUint16(b[4:6], uint16(t.Weekday()))
	binary.LittleEndian.PutUint16(b[6:8], uint16(t.Day()))
	binary.LittleEndian.PutUint16(b[8:10], uint16(t.Hour()))
	binary.LittleEndian.PutUint16(b[10:12], uint16(t.Minute()))
	binary.LittleEndian.PutUint16(b[12:14], uint16(t.Second()))
	binary.LittleEndian.PutUint16(b[14:16], uint16(t.Nanosecond()/1_000_000))
	return b
}

func buildFileHeader() []byte {
	hdr := make([]byte, FileHeaderSize)
	copy(hdr[0:8], []byte(FileMagic))
	return hdr
}

func newChunk() []byte {
	c := make([]byte, ChunkSize)
	copy(c[0:8], []byte(ChunkMagic))
	binary.LittleEndian.PutUint32(c[48:52], ChunkHeaderDataOffset)
	return c
}

func appendRecordToChunk(chunk []byte, pos int, recID uint64, writtenFT uint64, payload []byte) int {
	recSize := uint32(28 + len(payload))
	binary.LittleEndian.PutUint32(chunk[pos:pos+4], RecordMagic)
	binary.LittleEndian.PutUint32(chunk[pos+4:pos+8], recSize)
	binary.LittleEndian.PutUint64(chunk[pos+8:pos+16], recID)
	binary.LittleEndian.PutUint64(chunk[pos+16:pos+24], writtenFT)
	copy(chunk[pos+24:pos+24+len(payload)], payload)
	binary.LittleEndian.PutUint32(chunk[pos+24+len(payload):pos+int(recSize)], recSize)
	nextPos := pos + int(recSize)
	binary.LittleEndian.PutUint32(chunk[48:52], uint32(nextPos))
	return nextPos
}

func writeSecurityTemplate(tw *binxmlWriter) {
	tw.writeFragmentHeader()
	tw.startElem("Event", nil, false)
	tw.startElem("System", nil, false)
	tw.startElem("Provider", []testAttr{
		{name: "Name", isSub: true, subID: 0, valType: 0x01},
		{name: "Guid", isSub: true, optional: true, subID: 1, valType: 0x0f},
	}, true)
	tw.startElem("EventID", nil, false)
	tw.writeSub(2, 0x06, false)
	tw.endElem()
	tw.startElem("Level", nil, false)
	tw.writeSub(3, 0x04, false)
	tw.endElem()
	tw.startElem("Task", nil, false)
	tw.writeSub(4, 0x06, false)
	tw.endElem()
	tw.startElem("Opcode", nil, false)
	tw.writeSub(5, 0x04, false)
	tw.endElem()
	tw.startElem("Keywords", nil, false)
	tw.writeSub(6, 0x15, false)
	tw.endElem()
	tw.startElem("TimeCreated", []testAttr{
		{name: "SystemTime", isSub: true, subID: 7, valType: 0x11},
	}, true)
	tw.startElem("Execution", []testAttr{
		{name: "ProcessID", isSub: true, subID: 8, valType: 0x08},
		{name: "ThreadID", isSub: true, subID: 9, valType: 0x08},
	}, true)
	tw.startElem("Channel", nil, false)
	tw.writeSub(10, 0x01, false)
	tw.endElem()
	tw.startElem("Computer", nil, false)
	tw.writeSub(11, 0x01, false)
	tw.endElem()
	tw.startElemDep("Security", []testAttr{
		{name: "UserID", isSub: true, optional: true, subID: 12, valType: 0x13},
	}, true, 12)
	tw.endElem() // System
	tw.startElem("EventData", nil, false)
	tw.writeSub(13, 0x21, false)
	tw.endElem() // EventData
	tw.endElem() // Event
	tw.writeU8(0x00)
}

func buildNestedEventData(items []struct {
	name string
	text string
	sub  *subSpec
}) func(base int) []byte {
	return func(base int) []byte {
		nw := &binxmlWriter{base: base}
		nw.writeFragmentHeader()
		for _, it := range items {
			if it.name != "" {
				nw.startElem("Data", []testAttr{{name: "Name", text: it.name}}, false)
			} else {
				nw.startElem("Data", nil, false)
			}
			if it.sub != nil {
				nw.writeTextVal(decodeValue(it.sub.valType, it.sub.raw))
			} else {
				nw.writeTextVal(it.text)
			}
			nw.endElem()
		}
		nw.writeU8(0x00)
		return nw.buf
	}
}

func buildTestEVTX(t *testing.T) []byte {
	t.Helper()
	t1 := time.Date(2026, 5, 10, 14, 30, 0, 123456700, time.UTC)
	t2 := time.Date(2026, 5, 10, 14, 31, 0, 0, time.UTC)
	t3 := time.Date(2026, 5, 10, 14, 32, 0, 500000000, time.UTC)
	t4 := time.Date(2026, 5, 10, 14, 33, 0, 0, time.UTC)

	chunk1 := newChunk()
	pos := ChunkHeaderDataOffset

	// Record 1: Security 4624 (Audit Success), inline template, GUID, SID, SYSTEMTIME, UTF-16LE array
	w1 := &binxmlWriter{base: pos + 24}
	w1.writeFragmentHeader()
	guidBytes := encodeGUID(0x54849625, 0x5478, 0x4994, [8]byte{0xa5, 0xba, 0x3e, 0x3b, 0x03, 0x28, 0xc3, 0x0d})
	sidBytes := encodeSID(1, 5, 18)
	sysTimeBytes := encodeSysTime(t1)
	arrBytes := encodeUTF16Array([]string{"SeAssignPrimaryTokenPrivilege", "SeTcbPrivilege"})
	tplOff := writeTemplateInstance(w1, 1001, writeSecurityTemplate, 0, []subSpec{
		{valType: 0x01, raw: encodeUTF16Z("Microsoft-Windows-Security-Auditing")},
		{valType: 0x0f, raw: guidBytes},
		{valType: 0x06, raw: encodeU16(4624)},
		{valType: 0x04, raw: []byte{0}},
		{valType: 0x06, raw: encodeU16(12544)},
		{valType: 0x04, raw: []byte{0}},
		{valType: 0x15, raw: encodeU64(0x8020000000000000)},
		{valType: 0x11, raw: encodeU64(encodeFiletime(t1))},
		{valType: 0x08, raw: encodeU32(612)},
		{valType: 0x08, raw: encodeU32(1024)},
		{valType: 0x01, raw: encodeUTF16NoZ("Security")},
		{valType: 0x01, raw: encodeUTF16NoZ("DC01.corp.local")},
		{valType: 0x13, raw: sidBytes},
		{valType: 0x21, binxml: buildNestedEventData([]struct {
			name string
			text string
			sub  *subSpec
		}{
			{name: "TargetUserName", text: "alice\nadmin"},
			{name: "LogonType", text: "10"},
			{name: "EventTime", sub: &subSpec{valType: 0x12, raw: sysTimeBytes}},
			{name: "Privileges", sub: &subSpec{valType: 0x81, raw: arrBytes}},
			{name: "Ports", sub: &subSpec{valType: 0x88, raw: append(encodeU32(445), encodeU32(3389)...)}},
		})},
	})
	w1.writeU8(0x00)
	pos = appendRecordToChunk(chunk1, pos, 101, encodeFiletime(t1), w1.buf)

	// Record 2: Security 4625 (Audit Failure, Level 0), back-referenced template, NullType optional attributes
	w2 := &binxmlWriter{base: pos + 24}
	w2.writeFragmentHeader()
	writeTemplateInstance(w2, 1001, nil, tplOff, []subSpec{
		{valType: 0x01, raw: encodeUTF16NoZ("Microsoft-Windows-Security-Auditing")},
		{valType: 0x00}, // NullType optional Provider Guid -> omitted
		{valType: 0x06, raw: encodeU16(4625)},
		{valType: 0x04, raw: []byte{0}},
		{valType: 0x06, raw: encodeU16(12544)},
		{valType: 0x04, raw: []byte{0}},
		{valType: 0x15, raw: encodeU64(0x8010000000000000)},
		{valType: 0x11, raw: encodeU64(encodeFiletime(t2))},
		{valType: 0x08, raw: encodeU32(612)},
		{valType: 0x08, raw: encodeU32(2048)},
		{valType: 0x01, raw: encodeUTF16NoZ("Security")},
		{valType: 0x01, raw: encodeUTF16NoZ("DC01.corp.local")},
		{valType: 0x00}, // NullType optional Security UserID -> omitted
		{valType: 0x21, binxml: buildNestedEventData([]struct {
			name string
			text string
			sub  *subSpec
		}{
			{name: "TargetUserName", text: "bob"},
			{name: "IpAddress", text: "10.0.0.55"},
			{name: "LogonType", text: "3"},
		})},
	})
	w2.writeU8(0x00)
	pos = appendRecordToChunk(chunk1, pos, 102, encodeFiletime(t2), w2.buf)

	// Record 3: Security 4688 (Process Creation), back-referenced template + unnamed positional Data
	w3 := &binxmlWriter{base: pos + 24}
	w3.writeFragmentHeader()
	writeTemplateInstance(w3, 1001, nil, tplOff, []subSpec{
		{valType: 0x01, raw: encodeUTF16NoZ("Microsoft-Windows-Security-Auditing")},
		{valType: 0x00},
		{valType: 0x06, raw: encodeU16(4688)},
		{valType: 0x04, raw: []byte{0}},
		{valType: 0x06, raw: encodeU16(13312)},
		{valType: 0x04, raw: []byte{0}},
		{valType: 0x15, raw: encodeU64(0x8020000000000000)},
		{valType: 0x11, raw: encodeU64(encodeFiletime(t3))},
		{valType: 0x08, raw: encodeU32(4)},
		{valType: 0x08, raw: encodeU32(88)},
		{valType: 0x01, raw: encodeUTF16NoZ("Security")},
		{valType: 0x01, raw: encodeUTF16NoZ("WS01.corp.local")},
		{valType: 0x13, raw: encodeSID(1, 5, 21, 100, 200, 1001)},
		{valType: 0x21, binxml: buildNestedEventData([]struct {
			name string
			text string
			sub  *subSpec
		}{
			{name: "NewProcessName", text: `C:\Windows\System32\cmd.exe`},
			{name: "", text: "positional-arg"},
		})},
	})
	w3.writeU8(0x00)
	_ = appendRecordToChunk(chunk1, pos, 103, encodeFiletime(t3), w3.buf)

	// Chunk 2: System 7045 with UserData (direct BinXml without template)
	chunk2 := newChunk()
	pos2 := ChunkHeaderDataOffset
	w4 := &binxmlWriter{base: pos2 + 24}
	w4.writeFragmentHeader()
	w4.startElem("Event", nil, false)
	w4.startElem("System", nil, false)
	w4.startElem("Provider", []testAttr{{name: "Name", text: "Service Control Manager"}}, true)
	w4.startElem("EventID", nil, false)
	w4.writeTextVal("7045")
	w4.endElem()
	w4.startElem("Level", nil, false)
	w4.writeTextVal("4")
	w4.endElem()
	w4.startElem("TimeCreated", []testAttr{{name: "SystemTime", text: t4.Format(time.RFC3339Nano)}}, true)
	w4.startElem("Execution", []testAttr{{name: "ProcessID", text: "700"}, {name: "ThreadID", text: "704"}}, true)
	w4.startElem("Channel", nil, false)
	w4.writeTextVal("System")
	w4.endElem()
	w4.startElem("Computer", nil, false)
	w4.writeTextVal("DC01.corp.local")
	w4.endElem()
	w4.endElem() // System
	w4.startElem("UserData", nil, false)
	w4.startElem("ServiceInstall", nil, false)
	w4.startElem("ServiceName", nil, false)
	w4.writeTextVal("EvilSvc")
	w4.endElem()
	w4.startElem("ImagePath", nil, false)
	w4.writeTextVal(`C:\Temp\svc.exe`)
	w4.endElem()
	w4.endElem() // ServiceInstall
	w4.endElem() // UserData
	w4.endElem() // Event
	w4.writeU8(0x00)
	_ = appendRecordToChunk(chunk2, pos2, 104, encodeFiletime(t4), w4.buf)

	var img []byte
	img = append(img, buildFileHeader()...)
	img = append(img, chunk1...)
	img = append(img, chunk2...)
	return img
}

func TestIsEVTXHeader(t *testing.T) {
	if !IsEVTXHeader([]byte("ElfFile\x00extra")) {
		t.Fatal("expected valid EVTX header")
	}
	if IsEVTXHeader([]byte("ElfChnk\x00")) {
		t.Fatal("expected non-EVTX header to return false")
	}
	if IsEVTXHeader([]byte("ElfFile")) || IsEVTXHeader(nil) {
		t.Fatal("expected short/nil header to return false")
	}
}

func TestFiletimeToTime_AndSentinels(t *testing.T) {
	want := time.Date(2026, 1, 15, 12, 34, 56, 789000000, time.UTC)
	got, ok := FiletimeToTime(encodeFiletime(want))
	if !ok || !got.Equal(want) {
		t.Fatalf("got (%v, %v), want (%v, true)", got, ok, want)
	}
	for _, sentinel := range []uint64{0, 0x7fffffffffffffff, 0xffffffffffffffff, 10_000_000 * 400_000_000_000} {
		if ts, ok := FiletimeToTime(sentinel); ok || !ts.IsZero() {
			t.Fatalf("sentinel %#x should fail, got (%v, %v)", sentinel, ts, ok)
		}
	}
}

func TestDecodeKeywords_AuditBits(t *testing.T) {
	cases := []struct {
		raw  uint64
		want string
	}{
		{0, ""},
		{0x8020000000000000, "Audit Success (0x8020000000000000)"},
		{0x8010000000000000, "Audit Failure (0x8010000000000000)"},
		{0x8030000000000000, "Audit Failure, Audit Success (0x8030000000000000)"},
		{0x0000000000000004, "0x0000000000000004"},
	}
	for _, tc := range cases {
		if got := DecodeKeywords(tc.raw); got != tc.want {
			t.Errorf("DecodeKeywords(%#x) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestScanFile_SecurityAndSystemEvents(t *testing.T) {
	img := buildTestEVTX(t)
	var refs []RecordRef
	var events []*Event
	warnings, err := ScanFile(bytes.NewReader(img), int64(len(img)), func(ref RecordRef, ev *Event) error {
		refs = append(refs, ref)
		events = append(events, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("ScanFile error: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if len(events) != 4 {
		t.Fatalf("got %d events, want 4", len(events))
	}

	// Event 1: 4624
	ev1 := events[0]
	if ev1.EventID != 4624 || ev1.RecordID != 101 || ev1.Channel != "Security" {
		t.Fatalf("unexpected ev1 header: %+v", ev1)
	}
	if ev1.SecurityUserID != "S-1-5-18" {
		t.Fatalf("ev1 SecurityUserID = %q, want S-1-5-18", ev1.SecurityUserID)
	}
	if !strings.Contains(ev1.Keywords, "Audit Success") {
		t.Fatalf("ev1 Keywords = %q, want Audit Success", ev1.Keywords)
	}
	if ev1.EventData["EventTime"] != "2026-05-10T14:30:00.123Z" {
		t.Fatalf("ev1 SYSTEMTIME = %q", ev1.EventData["EventTime"])
	}
	if ev1.EventData["Privileges"] != "SeAssignPrimaryTokenPrivilege, SeTcbPrivilege" {
		t.Fatalf("ev1 array = %q", ev1.EventData["Privileges"])
	}
	if ev1.EventData["Ports"] != "445, 3389" {
		t.Fatalf("ev1 uint32 array = %q", ev1.EventData["Ports"])
	}
	sum1 := ev1.Summary()
	if strings.ContainsAny(sum1, "\r\n\t") {
		t.Fatalf("Summary not single-line: %q", sum1)
	}
	if !strings.Contains(sum1, "TargetUserName=alice admin") {
		t.Fatalf("Summary missing collapsed TargetUserName: %q", sum1)
	}

	// Event 2: 4625 (Level 0 -> INFO, Audit Failure)
	ev2 := events[1]
	if ev2.EventID != 4625 || ev2.SecurityUserID != "" {
		t.Fatalf("unexpected ev2: %+v", ev2)
	}
	if !strings.Contains(ev2.Keywords, "Audit Failure") {
		t.Fatalf("ev2 Keywords = %q", ev2.Keywords)
	}
	pr2 := ev2.ToParsedRecord()
	if pr2.Format != parser.FormatEVTX || pr2.Severity != parser.SeverityInfo || pr2.PID != "612" {
		t.Fatalf("unexpected pr2: %+v", pr2)
	}
	if pr2.Fields["TargetUserName"] != "bob" || pr2.Fields["IpAddress"] != "10.0.0.55" || pr2.Fields["LogonType"] != "3" {
		t.Fatalf("unexpected pr2 fields: %+v", pr2.Fields)
	}

	// Event 3: 4688
	ev3 := events[2]
	if ev3.EventID != 4688 || ev3.SecurityUserID != "S-1-5-21-100-200-1001" {
		t.Fatalf("unexpected ev3: %+v", ev3)
	}
	if ev3.EventData["data_0"] != "positional-arg" {
		t.Fatalf("ev3 positional data_0 = %q", ev3.EventData["data_0"])
	}

	// Event 4: System 7045 with UserData
	ev4 := events[3]
	if ev4.EventID != 7045 || ev4.Channel != "System" {
		t.Fatalf("unexpected ev4: %+v", ev4)
	}
	if ev4.UserData["ServiceInstall.ServiceName"] != "EvilSvc" {
		t.Fatalf("ev4 UserData = %+v", ev4.UserData)
	}
	pr4 := ev4.ToParsedRecord()
	if pr4.Fields["ServiceInstall.ImagePath"] != `C:\Temp\svc.exe` {
		t.Fatalf("pr4 UserData field = %v", pr4.Fields["ServiceInstall.ImagePath"])
	}
}

func TestReadRecordAt_RandomAccess(t *testing.T) {
	img := buildTestEVTX(t)
	var refs []RecordRef
	var seq []*Event
	_, err := ScanFile(bytes.NewReader(img), int64(len(img)), func(ref RecordRef, ev *Event) error {
		refs = append(refs, ref)
		seq = append(seq, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("ScanFile error: %v", err)
	}
	r := bytes.NewReader(img)
	for i, ref := range refs {
		got, err := ReadRecordAt(r, ref)
		if err != nil {
			t.Fatalf("ReadRecordAt[%d] error: %v", i, err)
		}
		if !reflect.DeepEqual(got, seq[i]) {
			t.Fatalf("ReadRecordAt[%d] mismatch:\n got:  %+v\n want: %+v", i, got, seq[i])
		}
	}
	if _, err := ReadRecordAt(r, RecordRef{ChunkOffset: FileHeaderSize, RecordOffset: ChunkHeaderDataOffset, RecordSize: 16}); err == nil {
		t.Fatal("expected error for invalid record size")
	}
}

func TestScanFile_CorruptAndTruncatedChunksResilience(t *testing.T) {
	base := buildTestEVTX(t)
	hdr := base[:FileHeaderSize]
	validChunk1 := make([]byte, ChunkSize)
	copy(validChunk1, base[FileHeaderSize:FileHeaderSize+ChunkSize])

	// Append corrupt framing after the 3 valid records in validChunk1
	freeOff := int(binary.LittleEndian.Uint32(validChunk1[48:52]))
	binary.LittleEndian.PutUint32(validChunk1[freeOff:freeOff+4], 0xdeadbeef)
	binary.LittleEndian.PutUint32(validChunk1[48:52], uint32(freeOff+64))

	corruptChunk := make([]byte, ChunkSize)
	copy(corruptChunk[0:8], []byte("BADCHNK\x00"))

	zeroChunk := make([]byte, ChunkSize)

	validChunk2 := make([]byte, ChunkSize)
	copy(validChunk2, base[FileHeaderSize+ChunkSize:FileHeaderSize+2*ChunkSize])

	truncatedChunk := make([]byte, 128)
	copy(truncatedChunk[0:8], []byte(ChunkMagic))

	var img []byte
	img = append(img, hdr...)
	img = append(img, validChunk1...)
	img = append(img, corruptChunk...)
	img = append(img, zeroChunk...)
	img = append(img, validChunk2...)
	img = append(img, truncatedChunk...)

	var gotIDs []int
	warnings, err := ScanFile(bytes.NewReader(img), int64(len(img)), func(ref RecordRef, ev *Event) error {
		gotIDs = append(gotIDs, ev.EventID)
		return nil
	})
	if err != nil {
		t.Fatalf("ScanFile returned fatal error: %v", err)
	}
	if len(warnings) < 3 {
		t.Fatalf("expected >= 3 warnings (corrupt record framing, corrupt chunk, truncated chunk), got %v", warnings)
	}
	wantIDs := []int{4624, 4625, 4688, 7045}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("salvaged event IDs = %v, want %v", gotIDs, wantIDs)
	}
}

func TestScanFile_HardcodedMSEVEN6WireBytes(t *testing.T) {
	// Hand-constructed raw [MS-EVEN6] wire bytes (NOT using binxmlWriter):
	// 4096-byte ElfFile header + 64 KiB ElfChnk chunk + 24-byte TemplateDef header +
	// DependencyId inside template + nested 0x21 BinXml WITHOUT DependencyId.
	chunk := make([]byte, ChunkSize)
	copy(chunk[0:8], []byte(ChunkMagic))

	recStart := 512
	binary.LittleEndian.PutUint32(chunk[recStart:recStart+4], RecordMagic)
	binary.LittleEndian.PutUint64(chunk[recStart+8:recStart+16], 77)
	binary.LittleEndian.PutUint64(chunk[recStart+16:recStart+24], 0x01dcb2e8a0000000)

	p := recStart + 24
	putU8 := func(v byte) { chunk[p] = v; p++ }
	putU16 := func(v uint16) { binary.LittleEndian.PutUint16(chunk[p:p+2], v); p += 2 }
	putU32 := func(v uint32) { binary.LittleEndian.PutUint32(chunk[p:p+4], v); p += 4 }
	putBytes := func(b []byte) { copy(chunk[p:p+len(b)], b); p += len(b) }
	putInlineName := func(ascii string) {
		putU32(uint32(p + 4))
		putU32(0)
		putU16(0)
		putU16(uint16(len(ascii)))
		for i := 0; i < len(ascii); i++ {
			putU16(uint16(ascii[i]))
		}
		putU16(0)
	}
	putUTF16Str := func(ascii string) []byte {
		b := make([]byte, len(ascii)*2)
		for i := 0; i < len(ascii); i++ {
			binary.LittleEndian.PutUint16(b[i*2:i*2+2], uint16(ascii[i]))
		}
		return b
	}

	putBytes([]byte{0x0f, 0x01, 0x01, 0x00})
	putBytes([]byte{0x0c, 0x01})
	putU32(0x11223344)
	tplOff := p + 4
	putU32(uint32(tplOff))

	// 24-byte [MS-EVEN6] TemplateDef
	putU32(0)
	putBytes([]byte{0x44, 0x33, 0x22, 0x11, 0xaa, 0xbb, 0xcc, 0xdd, 1, 2, 3, 4, 5, 6, 7, 8})
	dataSizePos := p
	putU32(0)
	tplBodyStart := p

	putBytes([]byte{0x0f, 0x01, 0x01, 0x00})
	putU8(0x01)
	putU16(0xffff)
	putU32(0)
	putInlineName("Event")
	putU8(0x02)
	putU8(0x01)
	putU16(0xffff)
	putU32(0)
	putInlineName("System")
	putU8(0x02)
	putU8(0x41)
	putU16(0xffff)
	putU32(0)
	putInlineName("Provider")
	attrSzPos := p
	putU32(0)
	attrStart := p
	putU8(0x06)
	putInlineName("Name")
	putBytes([]byte{0x0d, 0x00, 0x00, 0x01})
	binary.LittleEndian.PutUint32(chunk[attrSzPos:attrSzPos+4], uint32(p-attrStart))
	putU8(0x03)
	putU8(0x01)
	putU16(0xffff)
	putU32(0)
	putInlineName("EventID")
	putU8(0x02)
	putBytes([]byte{0x0d, 0x01, 0x00, 0x06})
	putU8(0x04)
	putU8(0x01)
	putU16(0xffff)
	putU32(0)
	putInlineName("Channel")
	putU8(0x02)
	putBytes([]byte{0x0d, 0x02, 0x00, 0x01})
	putU8(0x04)
	putU8(0x01)
	putU16(0xffff)
	putU32(0)
	putInlineName("Computer")
	putU8(0x02)
	putBytes([]byte{0x0d, 0x03, 0x00, 0x01})
	putU8(0x04)
	putU8(0x04) // </System>
	putU8(0x01)
	putU16(0xffff)
	putU32(0)
	putInlineName("EventData")
	putU8(0x02)
	putBytes([]byte{0x0d, 0x04, 0x00, 0x21})
	putU8(0x04)
	putU8(0x04)
	putU8(0x00) // </Event> + EOF
	binary.LittleEndian.PutUint32(chunk[dataSizePos:dataSizePos+4], uint32(p-tplBodyStart))

	sub0 := putUTF16Str("WinVerify")
	sub1 := []byte{0x16, 0x12} // 4630
	sub2 := putUTF16Str("Security")
	sub3 := putUTF16Str("HOST-RAW")

	putU32(5)
	putU16(uint16(len(sub0)))
	putBytes([]byte{0x01, 0x00})
	putU16(uint16(len(sub1)))
	putBytes([]byte{0x06, 0x00})
	putU16(uint16(len(sub2)))
	putBytes([]byte{0x01, 0x00})
	putU16(uint16(len(sub3)))
	putBytes([]byte{0x01, 0x00})
	sub4DescPos := p
	putU16(0)
	putBytes([]byte{0x21, 0x00})

	putBytes(sub0)
	putBytes(sub1)
	putBytes(sub2)
	putBytes(sub3)

	// Sub 4: nested 0x21 BinXml fragment WITHOUT DependencyId
	sub4Start := p
	putBytes([]byte{0x0f, 0x01, 0x01, 0x00})
	putU8(0x41)
	putU32(0)
	putInlineName("Data")
	dAttrSzPos := p
	putU32(0)
	dAttrStart := p
	putU8(0x06)
	putInlineName("Name")
	putBytes([]byte{0x05, 0x01})
	putU16(4)
	putBytes(putUTF16Str("User"))
	binary.LittleEndian.PutUint32(chunk[dAttrSzPos:dAttrSzPos+4], uint32(p-dAttrStart))
	putU8(0x02)
	putBytes([]byte{0x05, 0x01})
	putU16(5)
	putBytes(putUTF16Str("admin"))
	putU8(0x04)
	putU8(0x00)
	binary.LittleEndian.PutUint16(chunk[sub4DescPos:sub4DescPos+2], uint16(p-sub4Start))
	putU8(0x00)

	recSize := uint32((p + 4) - recStart)
	binary.LittleEndian.PutUint32(chunk[recStart+4:recStart+8], recSize)
	binary.LittleEndian.PutUint32(chunk[p:p+4], recSize)
	binary.LittleEndian.PutUint32(chunk[48:52], uint32(recStart)+recSize)

	img := append(buildFileHeader(), chunk...)
	var got []*Event
	warnings, err := ScanFile(bytes.NewReader(img), int64(len(img)), func(ref RecordRef, ev *Event) error {
		got = append(got, ev)
		return nil
	})
	if err != nil || len(warnings) != 0 || len(got) != 1 {
		t.Fatalf("ScanFile got=%d warnings=%v err=%v", len(got), warnings, err)
	}
	ev := got[0]
	if ev.EventID != 4630 || ev.RecordID != 77 || ev.Provider != "WinVerify" || ev.Channel != "Security" || ev.Computer != "HOST-RAW" || ev.EventData["User"] != "admin" {
		t.Fatalf("unexpected raw-wire event: %+v", ev)
	}
}

func TestHardening_AnsiUTF8_EmptyUserData_MultiPieceAttr(t *testing.T) {
	chunk := newChunk()
	pos := ChunkHeaderDataOffset
	w := &binxmlWriter{base: pos + 24}
	w.writeFragmentHeader()
	writeTemplateInstance(w, 2002, func(tw *binxmlWriter) {
		tw.writeFragmentHeader()
		tw.startElem("Event", nil, false)
		tw.startElem("System", nil, false)
		tw.writeU8(0x41)
		tw.writeU16(0xffff)
		tw.writeU32(0)
		tw.writeInlineName("Provider")
		szPos := len(tw.buf)
		tw.writeU32(0)
		aStart := len(tw.buf)
		tw.writeU8(0x06)
		tw.writeInlineName("Name")
		tw.writeU8(0x45)
		tw.writeU8(0x01)
		tw.writeU16(4)
		tw.writeUTF16("pre-")
		tw.writeSub(0, 0x01, false)
		tw.writeU8(0x05)
		tw.writeU8(0x01)
		tw.writeU16(5)
		tw.writeUTF16("-post")
		tw.patchU32(szPos, uint32(len(tw.buf)-aStart))
		tw.writeU8(0x03)
		tw.startElem("EventID", nil, false)
		tw.writeSub(1, 0x06, false)
		tw.endElem()
		tw.endElem()
		tw.startElem("EventData", nil, false)
		tw.startElem("Data", []testAttr{{name: "Name", text: "AnsiBad"}}, false)
		tw.writeSub(2, 0x02, false)
		tw.endElem()
		tw.endElem()
		tw.startElem("UserData", nil, true)
		tw.endElem()
		tw.writeU8(0x00)
	}, 0, []subSpec{
		{valType: 0x01, raw: encodeUTF16NoZ("mid")},
		{valType: 0x06, raw: encodeU16(9001)},
		{valType: 0x02, raw: []byte{'b', 'a', 'd', 0xff, 0xfe, 0x00}},
	})
	w.writeU8(0x00)
	_ = appendRecordToChunk(chunk, pos, 201, 0, w.buf)

	img := append(buildFileHeader(), chunk...)
	var got []*Event
	warnings, err := ScanFile(bytes.NewReader(img), int64(len(img)), func(ref RecordRef, ev *Event) error {
		got = append(got, ev)
		return nil
	})
	if err != nil || len(warnings) != 0 || len(got) != 1 {
		t.Fatalf("ScanFile got=%d warnings=%v err=%v", len(got), warnings, err)
	}
	ev := got[0]
	if ev.Provider != "pre-mid-post" {
		t.Fatalf("multi-piece attr Provider = %q, want pre-mid-post", ev.Provider)
	}
	if ev.EventData["AnsiBad"] != "bad\uFFFD" {
		t.Fatalf("sanitized AnsiBad = %q", ev.EventData["AnsiBad"])
	}
	if len(ev.UserData) != 0 {
		t.Fatalf("empty <UserData/> should produce no UserData entries, got %+v", ev.UserData)
	}
}
