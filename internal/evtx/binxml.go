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

const maxBinXMLDepth = 64

type xmlAttr struct {
	Name  string
	Value string
}

type xmlNode struct {
	Name     string
	Attrs    []xmlAttr
	Text     string
	Children []*xmlNode
}

func (n *xmlNode) attr(name string) string {
	if n == nil {
		return ""
	}
	for _, a := range n.Attrs {
		if a.Name == name {
			return a.Value
		}
	}
	return ""
}

func (n *xmlNode) child(name string) *xmlNode {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func (n *xmlNode) textContent() string {
	if n == nil {
		return ""
	}
	return n.Text
}

type tplAttrPiece struct {
	text      string
	isSub     bool
	subID     uint16
	valueType uint8
	optional  bool
}

type tplAttr struct {
	name   string
	pieces []tplAttrPiece
}

type tplChild struct {
	node      *tplNode
	text      string
	isSub     bool
	subID     uint16
	valueType uint8
	optional  bool
}

type tplNode struct {
	name  string
	attrs []tplAttr
	items []tplChild
}

type templateDef struct {
	id    uint32
	guid  [16]byte
	nodes []*tplNode
}

type subValue struct {
	valueType uint8
	start     int
	end       int
	raw       []byte
}

type binXMLDecoder struct {
	chunk     []byte
	templates map[uint32]*templateDef
	depth     int
}

func decodeBinXML(chunk []byte, start, end int, templates map[uint32]*templateDef) (*xmlNode, error) {
	if start < 0 || end < start || end > len(chunk) {
		return nil, fmt.Errorf("binxml bounds [%d:%d] out of range (len=%d)", start, end, len(chunk))
	}
	if templates == nil {
		templates = make(map[uint32]*templateDef)
	}
	d := &binXMLDecoder{
		chunk:     chunk,
		templates: templates,
	}
	nodes, err := d.parseFragment(start, end)
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		if n != nil {
			return n, nil
		}
	}
	return nil, fmt.Errorf("binxml fragment produced no element")
}

func (d *binXMLDecoder) parseFragment(start, end int) ([]*xmlNode, error) {
	if d.depth >= maxBinXMLDepth {
		return nil, fmt.Errorf("binxml recursion depth exceeded (%d)", maxBinXMLDepth)
	}
	d.depth++
	defer func() { d.depth-- }()

	cur := start
	var out []*xmlNode
	for cur < end {
		tok := d.chunk[cur]
		cur++
		switch tok {
		case 0x00:
			return out, nil
		case 0x0f:
			if cur+3 > end {
				return nil, fmt.Errorf("truncated fragment header")
			}
			cur += 3
		case 0x01, 0x41:
			tn, nextCur, err := d.parseTplElement(tok, cur, end)
			if err != nil {
				return nil, err
			}
			cur = nextCur
			n, err := d.instantiateNode(tn, nil)
			if err != nil {
				return nil, err
			}
			out = append(out, n)
		case 0x0c:
			nodes, nextCur, err := d.parseTemplateInstance(cur, end)
			if err != nil {
				return nil, err
			}
			cur = nextCur
			out = append(out, nodes...)
		default:
			return nil, fmt.Errorf("unexpected binxml fragment token 0x%02x at %d", tok, cur-1)
		}
	}
	return out, nil
}

func (d *binXMLDecoder) parseTemplateNodes(start, end int) ([]*tplNode, error) {
	if d.depth >= maxBinXMLDepth {
		return nil, fmt.Errorf("binxml template recursion depth exceeded (%d)", maxBinXMLDepth)
	}
	d.depth++
	defer func() { d.depth-- }()

	cur := start
	var nodes []*tplNode
	for cur < end {
		tok := d.chunk[cur]
		cur++
		switch tok {
		case 0x00:
			return nodes, nil
		case 0x0f:
			if cur+3 > end {
				return nil, fmt.Errorf("truncated template fragment header")
			}
			cur += 3
		case 0x01, 0x41:
			tn, nextCur, err := d.parseTplElement(tok, cur, end)
			if err != nil {
				return nil, err
			}
			cur = nextCur
			nodes = append(nodes, tn)
		default:
			return nil, fmt.Errorf("unexpected binxml template token 0x%02x at %d", tok, cur-1)
		}
	}
	return nodes, nil
}

func (d *binXMLDecoder) parseTplElement(tok byte, cur, end int) (*tplNode, int, error) {
	if d.depth >= maxBinXMLDepth {
		return nil, cur, fmt.Errorf("binxml element depth exceeded (%d)", maxBinXMLDepth)
	}
	d.depth++
	defer func() { d.depth-- }()

	if cur+10 > end {
		return nil, cur, fmt.Errorf("truncated OpenStartElement")
	}
	cur += 2 // depID (int16)
	cur += 4 // dataSize (uint32)
	name, nextCur, err := d.readName(cur, end)
	if err != nil {
		return nil, cur, err
	}
	cur = nextCur

	node := &tplNode{name: name}
	if tok&0x40 != 0 {
		if cur+4 > end {
			return nil, cur, fmt.Errorf("truncated attribute list size")
		}
		attrSize := int(binary.LittleEndian.Uint32(d.chunk[cur : cur+4]))
		cur += 4
		attrEnd := cur + attrSize
		if attrEnd > end {
			return nil, cur, fmt.Errorf("attribute list exceeds bounds")
		}
		for cur < attrEnd {
			atok := d.chunk[cur]
			cur++
			if atok != 0x06 && atok != 0x46 {
				return nil, cur, fmt.Errorf("unexpected attribute token 0x%02x", atok)
			}
			attr, acur, aerr := d.parseTplAttr(cur, attrEnd)
			if aerr != nil {
				return nil, cur, aerr
			}
			cur = acur
			node.attrs = append(node.attrs, attr)
			if atok&0x40 == 0 {
				break
			}
		}
		cur = attrEnd
	}

	if cur >= end {
		return nil, cur, fmt.Errorf("missing close start element token")
	}
	closeTok := d.chunk[cur]
	cur++
	switch closeTok {
	case 0x03:
		return node, cur, nil
	case 0x02:
	default:
		return nil, cur, fmt.Errorf("unexpected close start token 0x%02x", closeTok)
	}

	for cur < end {
		ctok := d.chunk[cur]
		cur++
		switch ctok {
		case 0x04:
			return node, cur, nil
		case 0x00:
			return node, cur, nil
		case 0x01, 0x41:
			child, ncur, err := d.parseTplElement(ctok, cur, end)
			if err != nil {
				return nil, cur, err
			}
			cur = ncur
			node.items = append(node.items, tplChild{node: child})
		case 0x05, 0x45:
			val, ncur, err := d.readValueText(cur, end)
			if err != nil {
				return nil, cur, err
			}
			cur = ncur
			node.items = append(node.items, tplChild{text: val})
		case 0x07, 0x47, 0x0b:
			s, ncur, err := d.readLenPrefixedUTF16(cur, end)
			if err != nil {
				return nil, cur, err
			}
			cur = ncur
			node.items = append(node.items, tplChild{text: s})
		case 0x08, 0x48:
			if cur+2 > end {
				return nil, cur, fmt.Errorf("truncated CharRef")
			}
			r := rune(binary.LittleEndian.Uint16(d.chunk[cur : cur+2]))
			cur += 2
			node.items = append(node.items, tplChild{text: string(r)})
		case 0x09, 0x49:
			ename, ncur, err := d.readName(cur, end)
			if err != nil {
				return nil, cur, err
			}
			cur = ncur
			node.items = append(node.items, tplChild{text: "&" + ename + ";"})
		case 0x0a:
			_, ncur, err := d.readName(cur, end)
			if err != nil {
				return nil, cur, err
			}
			cur = ncur
		case 0x0d, 0x0e:
			if cur+3 > end {
				return nil, cur, fmt.Errorf("truncated substitution token")
			}
			subID := binary.LittleEndian.Uint16(d.chunk[cur : cur+2])
			valType := d.chunk[cur+2]
			cur += 3
			node.items = append(node.items, tplChild{
				isSub:     true,
				subID:     subID,
				valueType: valType,
				optional:  ctok == 0x0e,
			})
		case 0x0c:
			instNodes, ncur, err := d.parseTemplateInstance(cur, end)
			if err != nil {
				return nil, cur, err
			}
			cur = ncur
			for _, in := range instNodes {
				node.items = append(node.items, tplChild{node: xmlToTpl(in)})
			}
		default:
			return nil, cur, fmt.Errorf("unexpected element content token 0x%02x at %d", ctok, cur-1)
		}
	}
	return node, cur, nil
}

func (d *binXMLDecoder) parseTplAttr(cur, end int) (tplAttr, int, error) {
	name, ncur, err := d.readName(cur, end)
	if err != nil {
		return tplAttr{}, cur, err
	}
	cur = ncur
	attr := tplAttr{name: name}
	for cur < end {
		vtok := d.chunk[cur]
		cur++
		switch vtok {
		case 0x05, 0x45:
			val, vcur, err := d.readValueText(cur, end)
			if err != nil {
				return tplAttr{}, cur, err
			}
			cur = vcur
			attr.pieces = append(attr.pieces, tplAttrPiece{text: val})
			if vtok&0x40 == 0 {
				return attr, cur, nil
			}
		case 0x08, 0x48:
			if cur+2 > end {
				return tplAttr{}, cur, fmt.Errorf("truncated attr CharRef")
			}
			r := rune(binary.LittleEndian.Uint16(d.chunk[cur : cur+2]))
			cur += 2
			attr.pieces = append(attr.pieces, tplAttrPiece{text: string(r)})
			if vtok&0x40 == 0 {
				return attr, cur, nil
			}
		case 0x09, 0x49:
			ename, vcur, err := d.readName(cur, end)
			if err != nil {
				return tplAttr{}, cur, err
			}
			cur = vcur
			attr.pieces = append(attr.pieces, tplAttrPiece{text: "&" + ename + ";"})
			if vtok&0x40 == 0 {
				return attr, cur, nil
			}
		case 0x0d, 0x0e:
			if cur+3 > end {
				return tplAttr{}, cur, fmt.Errorf("truncated attr substitution")
			}
			subID := binary.LittleEndian.Uint16(d.chunk[cur : cur+2])
			valType := d.chunk[cur+2]
			cur += 3
			attr.pieces = append(attr.pieces, tplAttrPiece{
				isSub:     true,
				subID:     subID,
				valueType: valType,
				optional:  vtok == 0x0e,
			})
			return attr, cur, nil
		default:
			return tplAttr{}, cur, fmt.Errorf("unexpected attr value token 0x%02x", vtok)
		}
	}
	return attr, cur, nil
}

func (d *binXMLDecoder) parseTemplateInstance(cur, end int) ([]*xmlNode, int, error) {
	if cur+9 > end {
		return nil, cur, fmt.Errorf("truncated TemplateInstance header")
	}
	_ = d.chunk[cur] // unknown uint8
	tplID := binary.LittleEndian.Uint32(d.chunk[cur+1 : cur+5])
	tplOffset := binary.LittleEndian.Uint32(d.chunk[cur+5 : cur+9])
	cur += 9

	var tpl *templateDef
	if int(tplOffset) == cur {
		parsed, nextCur, err := d.parseTemplateDefAt(int(tplOffset), end)
		if err != nil {
			return nil, cur, err
		}
		if parsed.id == 0 {
			parsed.id = tplID
		}
		d.templates[tplOffset] = parsed
		tpl = parsed
		cur = nextCur
	} else {
		cached, ok := d.templates[tplOffset]
		if !ok {
			if int(tplOffset) < 0 || int(tplOffset)+28 > len(d.chunk) {
				return nil, cur, fmt.Errorf("invalid template back-reference offset %d", tplOffset)
			}
			parsed, _, err := d.parseTemplateDefAt(int(tplOffset), len(d.chunk))
			if err != nil {
				return nil, cur, err
			}
			d.templates[tplOffset] = parsed
			cached = parsed
		}
		tpl = cached
	}

	if cur+4 > end {
		return nil, cur, fmt.Errorf("truncated substitution count")
	}
	numSubs := int(binary.LittleEndian.Uint32(d.chunk[cur : cur+4]))
	cur += 4
	if numSubs < 0 || cur+numSubs*4 > end {
		return nil, cur, fmt.Errorf("invalid substitution count %d", numSubs)
	}
	descs := make([]struct {
		size      uint16
		valueType uint8
	}, numSubs)
	for i := 0; i < numSubs; i++ {
		descs[i].size = binary.LittleEndian.Uint16(d.chunk[cur : cur+2])
		descs[i].valueType = d.chunk[cur+2]
		cur += 4
	}
	subs := make([]subValue, numSubs)
	for i := 0; i < numSubs; i++ {
		sz := int(descs[i].size)
		if cur+sz > end {
			return nil, cur, fmt.Errorf("substitution %d size %d exceeds bounds", i, sz)
		}
		subs[i] = subValue{
			valueType: descs[i].valueType,
			start:     cur,
			end:       cur + sz,
			raw:       d.chunk[cur : cur+sz],
		}
		cur += sz
	}

	out := make([]*xmlNode, 0, len(tpl.nodes))
	for _, tn := range tpl.nodes {
		n, err := d.instantiateNode(tn, subs)
		if err != nil {
			return nil, cur, err
		}
		out = append(out, n)
	}
	return out, cur, nil
}

func (d *binXMLDecoder) parseTemplateDefAt(offset, limit int) (*templateDef, int, error) {
	if offset < 0 || offset+28 > limit {
		return nil, offset, fmt.Errorf("truncated TemplateDef at %d", offset)
	}
	_ = binary.LittleEndian.Uint32(d.chunk[offset : offset+4]) // nextOffset
	tplID := binary.LittleEndian.Uint32(d.chunk[offset+4 : offset+8])
	var guid [16]byte
	copy(guid[:], d.chunk[offset+8:offset+24])
	dataSize := int(binary.LittleEndian.Uint32(d.chunk[offset+24 : offset+28]))
	bodyStart := offset + 28
	bodyEnd := bodyStart + dataSize
	if dataSize < 0 || bodyEnd > limit {
		return nil, offset, fmt.Errorf("template dataSize %d exceeds bounds at %d", dataSize, offset)
	}
	nodes, err := d.parseTemplateNodes(bodyStart, bodyEnd)
	if err != nil {
		return nil, offset, err
	}
	return &templateDef{id: tplID, guid: guid, nodes: nodes}, bodyEnd, nil
}

func (d *binXMLDecoder) instantiateNode(tn *tplNode, subs []subValue) (*xmlNode, error) {
	if d.depth >= maxBinXMLDepth {
		return nil, fmt.Errorf("binxml instantiation depth exceeded")
	}
	d.depth++
	defer func() { d.depth-- }()

	out := &xmlNode{Name: tn.name}
	for _, a := range tn.attrs {
		var sb strings.Builder
		omitted := true
		for _, p := range a.pieces {
			if !p.isSub {
				sb.WriteString(p.text)
				omitted = false
				continue
			}
			if int(p.subID) >= len(subs) {
				if !p.optional {
					omitted = false
				}
				continue
			}
			sv := subs[p.subID]
			if sv.valueType == 0x00 {
				if !p.optional {
					omitted = false
				}
				continue
			}
			omitted = false
			sb.WriteString(decodeValue(sv.valueType, sv.raw))
		}
		if !omitted {
			out.Attrs = append(out.Attrs, xmlAttr{Name: a.name, Value: sb.String()})
		}
	}
	var textBuf strings.Builder
	for _, item := range tn.items {
		if item.node != nil {
			child, err := d.instantiateNode(item.node, subs)
			if err != nil {
				return nil, err
			}
			out.Children = append(out.Children, child)
			continue
		}
		if !item.isSub {
			textBuf.WriteString(item.text)
			continue
		}
		if int(item.subID) >= len(subs) {
			continue
		}
		sv := subs[item.subID]
		if sv.valueType == 0x00 {
			continue
		}
		if sv.valueType == 0x21 {
			nested, err := d.parseFragment(sv.start, sv.end)
			if err != nil {
				return nil, err
			}
			out.Children = append(out.Children, nested...)
			continue
		}
		textBuf.WriteString(decodeValue(sv.valueType, sv.raw))
	}
	out.Text = textBuf.String()
	return out, nil
}

func xmlToTpl(n *xmlNode) *tplNode {
	if n == nil {
		return nil
	}
	tn := &tplNode{name: n.Name}
	for _, a := range n.Attrs {
		tn.attrs = append(tn.attrs, tplAttr{
			name:   a.Name,
			pieces: []tplAttrPiece{{text: a.Value}},
		})
	}
	if n.Text != "" {
		tn.items = append(tn.items, tplChild{text: n.Text})
	}
	for _, c := range n.Children {
		tn.items = append(tn.items, tplChild{node: xmlToTpl(c)})
	}
	return tn
}

func (d *binXMLDecoder) readName(cur, end int) (string, int, error) {
	if cur+4 > end {
		return "", cur, fmt.Errorf("truncated nameOffset")
	}
	nameOffset := int(binary.LittleEndian.Uint32(d.chunk[cur : cur+4]))
	cur += 4
	if nameOffset < 0 || nameOffset+8 > len(d.chunk) {
		return "", cur, fmt.Errorf("invalid nameOffset %d", nameOffset)
	}
	charCount := int(binary.LittleEndian.Uint16(d.chunk[nameOffset+6 : nameOffset+8]))
	strStart := nameOffset + 8
	strEnd := strStart + charCount*2
	if strEnd > len(d.chunk) {
		return "", cur, fmt.Errorf("name at %d exceeds chunk bounds", nameOffset)
	}
	s := decodeUTF16LE(d.chunk[strStart:strEnd])
	if nameOffset == cur {
		cur = strEnd
		if cur+2 <= end && d.chunk[cur] == 0 && d.chunk[cur+1] == 0 {
			cur += 2
		}
	}
	return s, cur, nil
}

func (d *binXMLDecoder) readLenPrefixedUTF16(cur, end int) (string, int, error) {
	if cur+2 > end {
		return "", cur, fmt.Errorf("truncated UTF-16 length")
	}
	charCount := int(binary.LittleEndian.Uint16(d.chunk[cur : cur+2]))
	cur += 2
	if cur+charCount*2 > end {
		return "", cur, fmt.Errorf("UTF-16 data exceeds bounds")
	}
	s := decodeUTF16LE(d.chunk[cur : cur+charCount*2])
	return s, cur + charCount*2, nil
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
		if cur+n > end {
			return "", cur, fmt.Errorf("AnsiString exceeds bounds")
		}
		return strings.TrimRight(string(d.chunk[cur:cur+n]), "\x00"), cur + n, nil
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
		if cur+sz > end {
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
		return strings.TrimRight(string(raw), "\x00")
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
				parts = append(parts, string(raw[start:i]))
				start = i + 1
			}
		}
		if start < len(raw) {
			parts = append(parts, string(raw[start:]))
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
