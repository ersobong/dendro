package evtx

import (
	"encoding/binary"
	"fmt"
	"strings"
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
	name   string
	hasDep bool
	depID  uint16
	attrs  []tplAttr
	items  []tplChild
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
			tn, nextCur, err := d.parseTplElement(tok, cur, end, false)
			if err != nil {
				return nil, err
			}
			cur = nextCur
			n, err := d.instantiateNode(tn, nil)
			if err != nil {
				return nil, err
			}
			if n != nil {
				out = append(out, n)
			}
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
			n, nextCur, err := d.parseTplElement(tok, cur, end, true)
			if err != nil {
				return nil, err
			}
			cur = nextCur
			nodes = append(nodes, n)
		default:
			return nil, fmt.Errorf("unexpected binxml template token 0x%02x at %d", tok, cur-1)
		}
	}
	return nodes, nil
}

func (d *binXMLDecoder) parseTplElement(tok byte, cur, end int, inTemplate bool) (*tplNode, int, error) {
	if d.depth >= maxBinXMLDepth {
		return nil, cur, fmt.Errorf("binxml element depth exceeded (%d)", maxBinXMLDepth)
	}
	d.depth++
	defer func() { d.depth-- }()

	var depID uint16
	hasDep := false
	if inTemplate {
		if cur+2 > end {
			return nil, cur, fmt.Errorf("truncated OpenStartElement depID")
		}
		depID = binary.LittleEndian.Uint16(d.chunk[cur : cur+2])
		hasDep = depID != 0xffff
		cur += 2
	}
	if cur+4 > end {
		return nil, cur, fmt.Errorf("truncated OpenStartElement dataSize")
	}
	cur += 4 // dataSize (uint32)
	name, nextCur, err := d.readName(cur, end)
	if err != nil {
		return nil, cur, err
	}
	cur = nextCur

	node := &tplNode{name: name, hasDep: hasDep, depID: depID}
	if tok&0x40 != 0 {
		if cur+4 > end {
			return nil, cur, fmt.Errorf("truncated attribute list size")
		}
		attrSizeU32 := binary.LittleEndian.Uint32(d.chunk[cur : cur+4])
		cur += 4
		if uint64(attrSizeU32) > uint64(end-cur) {
			return nil, cur, fmt.Errorf("attribute list exceeds bounds")
		}
		attrEnd := cur + int(attrSizeU32)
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
			child, ncur, err := d.parseTplElement(ctok, cur, end, inTemplate)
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

func isAttrValueToken(tok byte) bool {
	switch tok {
	case 0x05, 0x45, 0x08, 0x48, 0x09, 0x49, 0x0d, 0x0e:
		return true
	default:
		return false
	}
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
			if cur < end && isAttrValueToken(d.chunk[cur]) {
				continue
			}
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
		if tplOffset < ChunkHeaderDataOffset || uint64(tplOffset)+24 > uint64(len(d.chunk)) {
			return nil, cur, fmt.Errorf("invalid template back-reference offset %d", tplOffset)
		}
		cached, ok := d.templates[tplOffset]
		if !ok {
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
	numSubsU32 := binary.LittleEndian.Uint32(d.chunk[cur : cur+4])
	cur += 4
	if uint64(numSubsU32)*4 > uint64(end-cur) {
		return nil, cur, fmt.Errorf("invalid substitution count %d", numSubsU32)
	}
	numSubs := int(numSubsU32)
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
		if uint64(sz) > uint64(end-cur) {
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
		if n != nil {
			out = append(out, n)
		}
	}
	return out, cur, nil
}

func (d *binXMLDecoder) parseTemplateDefAt(offset, limit int) (*templateDef, int, error) {
	if offset < 0 || uint64(offset)+24 > uint64(limit) {
		return nil, offset, fmt.Errorf("truncated TemplateDef at %d", offset)
	}
	_ = binary.LittleEndian.Uint32(d.chunk[offset : offset+4]) // nextOffset
	var guid [16]byte
	copy(guid[:], d.chunk[offset+4:offset+20])
	tplID := binary.LittleEndian.Uint32(d.chunk[offset+4 : offset+8])
	dataSizeU32 := binary.LittleEndian.Uint32(d.chunk[offset+20 : offset+24])
	bodyStart := offset + 24
	if uint64(dataSizeU32) > uint64(limit-bodyStart) {
		return nil, offset, fmt.Errorf("template dataSize %d exceeds bounds at %d", dataSizeU32, offset)
	}
	bodyEnd := bodyStart + int(dataSizeU32)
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

	if tn.hasDep {
		if int(tn.depID) >= len(subs) || subs[tn.depID].valueType == 0x00 {
			return nil, nil
		}
	}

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
			if child != nil {
				out.Children = append(out.Children, child)
			}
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
