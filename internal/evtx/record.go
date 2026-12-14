package evtx

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ersobong/dendro/internal/parser"
)

type Event struct {
	RecordID       uint64
	WrittenTime    time.Time
	HasWrittenTime bool
	EventID        int
	Level          int
	Provider       string
	Channel        string
	Computer       string
	ProcessID      int
	ThreadID       int
	Opcode         int
	Task           int
	KeywordsRaw    uint64
	Keywords       string
	SecurityUserID string
	TimeCreated    time.Time
	HasTimeCreated bool
	EventData      map[string]string
	EventDataOrder []string
	UserData       map[string]string
	UserDataOrder  []string
}

func DecodeKeywords(raw uint64) string {
	const (
		auditFailureMask uint64 = 0x0010000000000000
		auditSuccessMask uint64 = 0x0020000000000000
	)
	if raw == 0 {
		return ""
	}
	var labels []string
	if raw&auditFailureMask != 0 {
		labels = append(labels, "Audit Failure")
	}
	if raw&auditSuccessMask != 0 {
		labels = append(labels, "Audit Success")
	}
	if len(labels) > 0 {
		return fmt.Sprintf("%s (0x%016x)", strings.Join(labels, ", "), raw)
	}
	return fmt.Sprintf("0x%016x", raw)
}

func MapLevel(level int) parser.Severity {
	switch level {
	case 1:
		return parser.SeverityFatal
	case 2:
		return parser.SeverityError
	case 3:
		return parser.SeverityWarn
	case 4, 0:
		return parser.SeverityInfo
	case 5:
		return parser.SeverityDebug
	default:
		return parser.SeverityUnknown
	}
}

func eventFromXML(root *xmlNode, ref RecordRef) (*Event, error) {
	if root == nil {
		return nil, fmt.Errorf("nil XML root")
	}
	evNode := root
	if evNode.Name != "Event" {
		evNode = root.child("Event")
	}
	if evNode == nil {
		return nil, fmt.Errorf("missing <Event> element")
	}
	sysNode := evNode.child("System")
	if sysNode == nil {
		return nil, fmt.Errorf("missing <System> element")
	}

	ev := &Event{
		RecordID:       ref.EventRecordID,
		WrittenTime:    ref.WrittenTime,
		HasWrittenTime: ref.HasWrittenTime,
	}

	if pNode := sysNode.child("Provider"); pNode != nil {
		ev.Provider = pNode.attr("Name")
	}
	if idNode := sysNode.child("EventID"); idNode != nil {
		if v, err := strconv.Atoi(strings.TrimSpace(idNode.textContent())); err == nil {
			ev.EventID = v
		}
	}
	if recNode := sysNode.child("EventRecordID"); recNode != nil && ev.RecordID == 0 {
		if v, err := strconv.ParseUint(strings.TrimSpace(recNode.textContent()), 10, 64); err == nil {
			ev.RecordID = v
		}
	}
	if lvlNode := sysNode.child("Level"); lvlNode != nil {
		if v, err := strconv.Atoi(strings.TrimSpace(lvlNode.textContent())); err == nil {
			ev.Level = v
		}
	}
	if tskNode := sysNode.child("Task"); tskNode != nil {
		if v, err := strconv.Atoi(strings.TrimSpace(tskNode.textContent())); err == nil {
			ev.Task = v
		}
	}
	if opcNode := sysNode.child("Opcode"); opcNode != nil {
		if v, err := strconv.Atoi(strings.TrimSpace(opcNode.textContent())); err == nil {
			ev.Opcode = v
		}
	}
	if kwNode := sysNode.child("Keywords"); kwNode != nil {
		if txt := strings.TrimSpace(kwNode.textContent()); txt != "" {
			var raw uint64
			var perr error
			if strings.HasPrefix(txt, "0x") || strings.HasPrefix(txt, "0X") {
				raw, perr = strconv.ParseUint(txt[2:], 16, 64)
			} else {
				raw, perr = strconv.ParseUint(txt, 10, 64)
			}
			if perr == nil {
				ev.KeywordsRaw = raw
				ev.Keywords = DecodeKeywords(raw)
			}
		}
	}
	if tcNode := sysNode.child("TimeCreated"); tcNode != nil {
		if ts := strings.TrimSpace(tcNode.attr("SystemTime")); ts != "" {
			if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
				ev.TimeCreated = t.UTC()
				ev.HasTimeCreated = true
			} else if t, err := time.Parse(time.RFC3339, ts); err == nil {
				ev.TimeCreated = t.UTC()
				ev.HasTimeCreated = true
			}
		}
	}
	if execNode := sysNode.child("Execution"); execNode != nil {
		if v, err := strconv.Atoi(strings.TrimSpace(execNode.attr("ProcessID"))); err == nil {
			ev.ProcessID = v
		}
		if v, err := strconv.Atoi(strings.TrimSpace(execNode.attr("ThreadID"))); err == nil {
			ev.ThreadID = v
		}
	}
	if chNode := sysNode.child("Channel"); chNode != nil {
		ev.Channel = chNode.textContent()
	}
	if compNode := sysNode.child("Computer"); compNode != nil {
		ev.Computer = compNode.textContent()
	}
	if secNode := sysNode.child("Security"); secNode != nil {
		ev.SecurityUserID = secNode.attr("UserID")
	}

	if edNode := evNode.child("EventData"); edNode != nil {
		ev.EventData = make(map[string]string)
		posIdx := 0
		for _, d := range edNode.Children {
			if d.Name == "Data" {
				key := d.attr("Name")
				if key == "" {
					key = fmt.Sprintf("data_%d", posIdx)
					posIdx++
				}
				if _, exists := ev.EventData[key]; !exists {
					ev.EventDataOrder = append(ev.EventDataOrder, key)
				}
				ev.EventData[key] = d.textContent()
			} else if d.Name != "" {
				if _, exists := ev.EventData[d.Name]; !exists {
					ev.EventDataOrder = append(ev.EventDataOrder, d.Name)
				}
				ev.EventData[d.Name] = d.textContent()
			}
		}
	}

	if udNode := evNode.child("UserData"); udNode != nil && (len(udNode.Children) > 0 || strings.TrimSpace(udNode.textContent()) != "") {
		ev.UserData = make(map[string]string)
		var flatten func(n *xmlNode, prefix string)
		flatten = func(n *xmlNode, prefix string) {
			if n == nil {
				return
			}
			if len(n.Children) == 0 {
				key := prefix
				if key == "" {
					key = n.Name
				}
				if key != "" {
					if _, exists := ev.UserData[key]; !exists {
						ev.UserDataOrder = append(ev.UserDataOrder, key)
					}
					ev.UserData[key] = n.textContent()
				}
				return
			}
			for _, c := range n.Children {
				nextPrefix := c.Name
				if prefix != "" && c.Name != "" {
					nextPrefix = prefix + "." + c.Name
				} else if prefix != "" {
					nextPrefix = prefix
				}
				flatten(c, nextPrefix)
			}
		}
		if len(udNode.Children) == 0 {
			ev.UserDataOrder = append(ev.UserDataOrder, "UserData")
			ev.UserData["UserData"] = udNode.textContent()
		} else {
			flatten(udNode, "")
		}
	}

	return ev, nil
}

func (e *Event) Summary() string {
	var parts []string
	parts = append(parts, fmt.Sprintf("EventID=%d", e.EventID))
	if e.Channel != "" {
		parts = append(parts, "Channel="+collapseSpaces(e.Channel))
	}
	if e.Provider != "" {
		parts = append(parts, "Provider="+collapseSpaces(e.Provider))
	}
	if strings.Contains(e.Keywords, "Audit Success") || strings.Contains(e.Keywords, "Audit Failure") {
		parts = append(parts, "Keywords="+collapseSpaces(e.Keywords))
	}
	for _, k := range e.EventDataOrder {
		v := collapseSpaces(e.EventData[k])
		if v == "" {
			continue
		}
		parts = append(parts, k+"="+v)
	}
	for _, k := range e.UserDataOrder {
		v := collapseSpaces(e.UserData[k])
		if v == "" {
			continue
		}
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, " ")
}

func collapseSpaces(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	return strings.Join(strings.Fields(s), " ")
}

func (e *Event) ToParsedRecord() parser.ParsedRecord {
	pr := parser.ParsedRecord{
		Format:   parser.FormatEVTX,
		Severity: MapLevel(e.Level),
		Service:  e.Provider,
		Host:     e.Computer,
		Message:  e.Summary(),
	}
	if e.HasTimeCreated {
		pr.Timestamp = e.TimeCreated.UTC()
		pr.HasTimestamp = true
	} else if e.HasWrittenTime {
		pr.Timestamp = e.WrittenTime.UTC()
		pr.HasTimestamp = true
	}
	if pr.HasTimestamp {
		pr.TimestampLayout = time.RFC3339Nano
		pr.RawTimestamp = pr.Timestamp.Format(time.RFC3339Nano)
	}
	if e.ProcessID > 0 {
		pr.PID = strconv.Itoa(e.ProcessID)
	}
	pr.EnsureFields()
	pr.Fields["event_id"] = e.EventID
	pr.Fields["event_record_id"] = e.RecordID
	pr.Fields["channel"] = e.Channel
	pr.Fields["opcode"] = e.Opcode
	pr.Fields["task"] = e.Task
	pr.Fields["thread_id"] = e.ThreadID
	pr.Fields["keywords"] = e.Keywords
	pr.Fields["security_user_id"] = e.SecurityUserID
	for _, k := range e.EventDataOrder {
		if _, exists := pr.Fields[k]; !exists {
			pr.Fields[k] = e.EventData[k]
		}
	}
	for _, k := range e.UserDataOrder {
		if _, exists := pr.Fields[k]; !exists {
			pr.Fields[k] = e.UserData[k]
		}
	}
	return pr
}
