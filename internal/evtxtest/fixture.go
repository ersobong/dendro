package evtxtest

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unicode/utf16"
)

// Default timestamps used by tests.
var (
	DefaultT1 = time.Date(2026, 5, 10, 14, 30, 0, 123456700, time.UTC)
	DefaultT2 = time.Date(2026, 5, 10, 14, 31, 0, 0, time.UTC)
	DefaultT3 = time.Date(2026, 5, 10, 14, 32, 0, 0, time.UTC)
)

// evtxTestAttr represents an attribute in the synthetic EVTX.
type evtxTestAttr struct {
	name     string
	isSub    bool
	optional bool
	subID    uint16
	valType  uint8
	text     string
}

// evtxTestSub represents a sub-element in the synthetic EVTX.
type evtxTestSub struct {
	valType uint8
	raw     []byte
	binxml  func(base int) []byte
}

// evtxBinXMLWriter writes BinXML data.
type evtxBinXMLWriter struct {
	base       int
	inTemplate bool
	buf        []byte
}

func (w *evtxBinXMLWriter) curOffset() int  { return w.base + len(w.buf) }
func (w *evtxBinXMLWriter) writeU8(v uint8) { w.buf = append(w.buf, v) }
func (w *evtxBinXMLWriter) writeU16(v uint16) {
	var b [2]byte
	binary.LittleEndian.PutUint16(b[:], v)
	w.buf = append(w.buf, b[:]...)
}
func (w *evtxBinXMLWriter) writeU32(v uint32) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	w.buf = append(w.buf, b[:]...)
}
func (w *evtxBinXMLWriter) patchU32(pos int, v uint32) {
	binary.LittleEndian.PutUint32(w.buf[pos:pos+4], v)
}
func (w *evtxBinXMLWriter) writeInlineName(name string) {
	w.writeU32(uint32(w.curOffset() + 4))
	w.writeU32(0)
	w.writeU16(0)
	runes := utf16.Encode([]rune(name))
	w.writeU16(uint16(len(runes)))
	for _, r := range runes {
		w.writeU16(r)
	}
	w.writeU16(0)
}
func (w *evtxBinXMLWriter) writeFragmentHeader() {
	w.writeU8(0x0f)
	w.writeU8(0x01)
	w.writeU8(0x01)
	w.writeU8(0x00)
}
func (w *evtxBinXMLWriter) startElemDep(name string, attrs []evtxTestAttr, empty bool, depID uint16) {
	if len(attrs) > 0 {
		w.writeU8(0x41)
	} else {
		w.writeU8(0x01)
	}
	if w.inTemplate {
		w.writeU16(depID)
		w.writeU32(0)
	} else {
		w.writeU32(0)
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
func (w *evtxBinXMLWriter) startElem(name string, attrs []evtxTestAttr, empty bool) {
	w.startElemDep(name, attrs, empty, 0xffff)
}
func (w *evtxBinXMLWriter) endElem() { w.writeU8(0x04) }
func (w *evtxBinXMLWriter) writeSub(subID uint16, valType uint8) {
	w.writeU8(0x0d)
	w.writeU16(subID)
	w.writeU8(valType)
}
func (w *evtxBinXMLWriter) writeTextVal(s string) {
	w.writeU8(0x05)
	w.writeU8(0x01)
	runes := utf16.Encode([]rune(s))
	w.writeU16(uint16(len(runes)))
	for _, r := range runes {
		w.writeU16(r)
	}
}

func evtxEncodeUTF16NoZ(s string) []byte {
	runes := utf16.Encode([]rune(s))
	b := make([]byte, len(runes)*2)
	for i, r := range runes {
		binary.LittleEndian.PutUint16(b[i*2:i*2+2], r)
	}
	return b
}
func evtxEncodeU16(v uint16) []byte {
	var b [2]byte
	binary.LittleEndian.PutUint16(b[:], v)
	return b[:]
}
func evtxEncodeU64(v uint64) []byte {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	return b[:]
}
func evtxEncodeFiletime(t time.Time) uint64 {
	const epochDiff = 11644473600
	sec := uint64(t.UTC().Unix() + epochDiff)
	nsec := uint64(t.UTC().Nanosecond())
	return sec*10_000_000 + nsec/100
}

func evtxWriteTemplateInstance(w *evtxBinXMLWriter, tplID uint32, inlineTpl func(tw *evtxBinXMLWriter), backRefOffset uint32, subs []evtxTestSub) uint32 {
	w.writeU8(0x0c)
	w.writeU8(0x01)
	w.writeU32(tplID)
	var tplOff uint32
	if inlineTpl != nil {
		tplOff = uint32(w.curOffset() + 4)
		w.writeU32(tplOff)
		w.writeU32(0) // nextOffset (4B)
		guid := make([]byte, 16)
		binary.LittleEndian.PutUint32(guid[0:4], tplID)
		w.buf = append(w.buf, guid...) // guid (16B)
		dsPos := len(w.buf)
		w.writeU32(0) // dataSize (4B) -> 24-byte TemplateDef header
		bodyStart := len(w.buf)
		tw := &evtxBinXMLWriter{base: w.curOffset(), inTemplate: true}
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
		w.writeU16(0)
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

func evtxAppendRecord(chunk []byte, pos int, recID, writtenFT uint64, payload []byte) int {
	recSize := uint32(28 + len(payload))
	binary.LittleEndian.PutUint32(chunk[pos:pos+4], 0x00002a2a)
	binary.LittleEndian.PutUint32(chunk[pos+4:pos+8], recSize)
	binary.LittleEndian.PutUint64(chunk[pos+8:pos+16], recID)
	binary.LittleEndian.PutUint64(chunk[pos+16:pos+24], writtenFT)
	copy(chunk[pos+24:pos+24+len(payload)], payload)
	binary.LittleEndian.PutUint32(chunk[pos+24+len(payload):pos+int(recSize)], recSize)
	nextPos := pos + int(recSize)
	binary.LittleEndian.PutUint32(chunk[48:52], uint32(nextPos))
	return nextPos
}

func evtxBuildNestedEventData(kv [][2]string) func(base int) []byte {
	return func(base int) []byte {
		nw := &evtxBinXMLWriter{base: base}
		nw.writeFragmentHeader()
		for _, pair := range kv {
			nw.startElem("Data", []evtxTestAttr{{name: "Name", text: pair[0]}}, false)
			nw.writeTextVal(pair[1])
			nw.endElem()
		}
		nw.writeU8(0x00)
		return nw.buf
	}
}

// buildSyntheticEVTX builds a synthetic EVTX file with the given timestamps.
func buildSyntheticEVTX(t1, t2, t3 time.Time) []byte {
	hdr := make([]byte, 4096)
	copy(hdr[0:8], []byte("ElfFile\x00"))

	newChunk := func() []byte {
		c := make([]byte, 65536)
		copy(c[0:8], []byte("ElfChnk\x00"))
		binary.LittleEndian.PutUint32(c[48:52], 512)
		return c
	}

	writeSecTpl := func(tw *evtxBinXMLWriter) {
		tw.writeFragmentHeader()
		tw.startElem("Event", nil, false)
		tw.startElem("System", nil, false)
		tw.startElem("Provider", []evtxTestAttr{{name: "Name", isSub: true, subID: 0, valType: 0x01}}, true)
		tw.startElem("EventID", nil, false)
		tw.writeSub(1, 0x06)
		tw.endElem()
		tw.startElem("Level", nil, false)
		tw.writeSub(2, 0x04)
		tw.endElem()
		tw.startElem("Keywords", nil, false)
		tw.writeSub(3, 0x15)
		tw.endElem()
		tw.startElem("TimeCreated", []evtxTestAttr{{name: "SystemTime", isSub: true, subID: 4, valType: 0x11}}, true)
		tw.startElem("Channel", nil, false)
		tw.writeSub(5, 0x01)
		tw.endElem()
		tw.startElem("Computer", nil, false)
		tw.writeSub(6, 0x01)
		tw.endElem()
		tw.endElem()
		tw.startElem("EventData", nil, false)
		tw.writeSub(7, 0x21)
		tw.endElem()
		tw.endElem()
		tw.writeU8(0x00)
	}

	chunk1 := newChunk()
	pos := 512

	w1 := &evtxBinXMLWriter{base: pos + 24}
	w1.writeFragmentHeader()
	tplOff := evtxWriteTemplateInstance(w1, 1001, writeSecTpl, 0, []evtxTestSub{
		{valType: 0x01, raw: evtxEncodeUTF16NoZ("Microsoft-Windows-Security-Auditing")},
		{valType: 0x06, raw: evtxEncodeU16(4624)},
		{valType: 0x04, raw: []byte{4}},
		{valType: 0x15, raw: evtxEncodeU64(0x8020000000000000)},
		{valType: 0x11, raw: evtxEncodeU64(evtxEncodeFiletime(t1))},
		{valType: 0x01, raw: evtxEncodeUTF16NoZ("Security")},
		{valType: 0x01, raw: evtxEncodeUTF16NoZ("DC01.corp.local")},
		{valType: 0x21, binxml: evtxBuildNestedEventData([][2]string{{"TargetUserName", "alice"}, {"IpAddress", "10.0.0.10"}, {"LogonType", "10"}})},
	})
	w1.writeU8(0x00)
	pos = evtxAppendRecord(chunk1, pos, 101, evtxEncodeFiletime(t1), w1.buf)

	w2 := &evtxBinXMLWriter{base: pos + 24}
	w2.writeFragmentHeader()
	evtxWriteTemplateInstance(w2, 1001, nil, tplOff, []evtxTestSub{
		{valType: 0x01, raw: evtxEncodeUTF16NoZ("Microsoft-Windows-Security-Auditing")},
		{valType: 0x06, raw: evtxEncodeU16(4625)},
		{valType: 0x04, raw: []byte{0}},
		{valType: 0x15, raw: evtxEncodeU64(0x8010000000000000)},
		{valType: 0x11, raw: evtxEncodeU64(evtxEncodeFiletime(t2))},
		{valType: 0x01, raw: evtxEncodeUTF16NoZ("Security")},
		{valType: 0x01, raw: evtxEncodeUTF16NoZ("DC01.corp.local")},
		{valType: 0x21, binxml: evtxBuildNestedEventData([][2]string{{"TargetUserName", "bob"}, {"IpAddress", "10.0.0.55"}, {"LogonType", "3"}})},
	})
	w2.writeU8(0x00)
	_ = evtxAppendRecord(chunk1, pos, 102, evtxEncodeFiletime(t2), w2.buf)

	chunk2 := newChunk()
	pos2 := 512
	w3 := &evtxBinXMLWriter{base: pos2 + 24}
	w3.writeFragmentHeader()
	w3.startElem("Event", nil, false)
	w3.startElem("System", nil, false)
	w3.startElem("Provider", []evtxTestAttr{{name: "Name", text: "Service Control Manager"}}, true)
	w3.startElem("EventID", nil, false)
	w3.writeTextVal("7045")
	w3.endElem()
	w3.startElem("Level", nil, false)
	w3.writeTextVal("3")
	w3.endElem()
	w3.startElem("TimeCreated", []evtxTestAttr{{name: "SystemTime", text: t3.UTC().Format(time.RFC3339Nano)}}, true)
	w3.startElem("Channel", nil, false)
	w3.writeTextVal("System")
	w3.endElem()
	w3.startElem("Computer", nil, false)
	w3.writeTextVal("DC01.corp.local")
	w3.endElem()
	w3.endElem()
	w3.startElem("UserData", nil, false)
	w3.startElem("ServiceInstall", nil, false)
	w3.startElem("ServiceName", nil, false)
	w3.writeTextVal("EvilSvc")
	w3.endElem()
	w3.startElem("ImagePath", nil, false)
	w3.writeTextVal(`C:\Temp\svc.exe`)
	w3.endElem()
	w3.endElem()
	w3.endElem()
	w3.endElem()
	w3.writeU8(0x00)
	_ = evtxAppendRecord(chunk2, pos2, 103, evtxEncodeFiletime(t3), w3.buf)

	out := make([]byte, 0, len(hdr)+len(chunk1)+len(chunk2))
	out = append(out, hdr...)
	out = append(out, chunk1...)
	out = append(out, chunk2...)
	return out
}

// BuildSampleEVTXWithTimes returns a synthetic EVTX file with the given timestamps.
func BuildSampleEVTXWithTimes(t1, t2, t3 time.Time) []byte {
	return buildSyntheticEVTX(t1, t2, t3)
}

// BuildSampleEVTX returns a synthetic EVTX file with default timestamps.
func BuildSampleEVTX() []byte {
	return BuildSampleEVTXWithTimes(DefaultT1, DefaultT2, DefaultT3)
}

// BuildCorruptPartialEVTX returns a synthetic EVTX file with a corrupt chunk after valid records.
func BuildCorruptPartialEVTX() []byte {
	sample := BuildSampleEVTX()
	badChunk := make([]byte, 65536)
	copy(badChunk[0:8], []byte("BadChnk\x00"))
	out := make([]byte, 0, 4096+65536+len(badChunk))
	out = append(out, sample[:4096+65536]...)
	out = append(out, badChunk...)
	return out
}

// BuildZeroRecordEVTX returns a synthetic EVTX file with a corrupt chunk and no valid records.
func BuildZeroRecordEVTX() []byte {
	hdr := make([]byte, 4096)
	copy(hdr[0:8], []byte("ElfFile\x00"))
	newChunk := func() []byte {
		c := make([]byte, 65536)
		copy(c[0:8], []byte("BadChnk\x00"))
		binary.LittleEndian.PutUint32(c[48:52], 512)
		return c
	}
	chunk2 := newChunk()
	out := make([]byte, 0, len(hdr)+len(chunk2))
	out = append(out, hdr...)
	out = append(out, chunk2...)
	return out
}

// BuildTruncatedHeaderEVTX returns a truncated header (64 bytes).
func BuildTruncatedHeaderEVTX() []byte {
	b := make([]byte, 64)
	copy(b[0:8], []byte("ElfFile\x00"))
	return b
}

// WriteSampleEVTX writes a synthetic EVTX file to the given directory and returns the path.
func WriteSampleEVTX(t *testing.T, dir, name string) string {
	t.Helper()
	data := BuildSampleEVTX()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatalf("write evtx: %v", err)
	}
	return p
}
