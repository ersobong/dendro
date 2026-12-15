package schema

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ersobong/dendro/internal/config"
	"github.com/ersobong/dendro/internal/evtxtest"
	"github.com/ersobong/dendro/internal/llm"
	"github.com/ersobong/dendro/internal/parser"
	"github.com/ersobong/dendro/internal/store"
)

func findField(fields []FieldProfile, name string) (FieldProfile, bool) {
	for _, f := range fields {
		if f.Name == name {
			return f, true
		}
	}
	return FieldProfile{}, false
}

func TestProfileStoreAndRecords(t *testing.T) {
	dir := t.TempDir()
	jsonlData := `{"timestamp":"2025-05-01T10:00:00Z","level":"info","service":"gw","host":"edge-1","message":"ok","x_trace_id":"550e8400-e29b-41d4-a716-446655440000","req_dur_ms":42,"uid":"u-100","upstream_addr":"10.0.1.5:8080","http_status":200,"latency":"12ms","callback_url":"https://api.example.com/hook","uri_path":"/v1/orders","mode":"fast"}
{"timestamp":"2025-05-01T10:00:01Z","level":"error","service":"gw","host":"edge-1","message":"upstream timeout","x_trace_id":"660e8400-e29b-41d4-a716-446655440001","req_dur_ms":180,"uid":"u-101","upstream_addr":"10.0.1.6:8080","http_status":502,"latency":"45ms","callback_url":"https://api.example.com/hook2","uri_path":"/v1/checkout","mode":"safe"}
{"timestamp":"2025-05-01T10:00:02Z","level":"info","service":"gw","host":"edge-1","message":"retry ok","x_trace_id":"770e8400-e29b-41d4-a716-446655440002","req_dur_ms":15,"uid":"u-102","upstream_addr":"10.0.1.7:8080","http_status":200,"latency":"5ms","callback_url":"https://api.example.com/hook3","uri_path":"/v1/orders","mode":"fast"}
`
	if err := os.WriteFile(filepath.Join(dir, "app.jsonl"), []byte(jsonlData), 0o644); err != nil {
		t.Fatal(err)
	}
	syslog5424 := "<34>1 2025-05-01T10:00:03Z gw1 auth 404 - - user login\n"
	if err := os.WriteFile(filepath.Join(dir, "rfc5424.log"), []byte(syslog5424), 0o644); err != nil {
		t.Fatal(err)
	}
	syslog3164 := "May  1 10:00:04 gw2 sshd[55]: session opened\n"
	if err := os.WriteFile(filepath.Join(dir, "rfc3164.log"), []byte(syslog3164), 0o644); err != nil {
		t.Fatal(err)
	}
	textLog := "2025-05-01T10:00:05Z INFO worker job finished retries=2\n"
	if err := os.WriteFile(filepath.Join(dir, "worker.log"), []byte(textLog), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	rep := ProfileStore(st)
	if rep.TotalLines != 6 || rep.SampledLines != 6 {
		t.Fatalf("unexpected counts: total=%d sampled=%d", rep.TotalLines, rep.SampledLines)
	}
	if len(rep.Formats) < 3 || len(rep.TimestampLayouts) == 0 {
		t.Errorf("expected formats and timestamp layouts, got formats=%+v layouts=%+v", rep.Formats, rep.TimestampLayouts)
	}
	for _, cname := range []string{"timestamp", "severity", "host", "service", "pid", "message"} {
		if cf, ok := findField(rep.CanonicalFields, cname); !ok || cf.PresenceCount == 0 || cf.Category != "canonical" {
			t.Errorf("missing or invalid canonical field %s: %+v", cname, cf)
		}
	}

	checks := []struct {
		name, typ, sem string
	}{
		{"upstream_addr", "ip_address", "network_endpoint"},
		{"x_trace_id", "uuid", "correlation_id"},
		{"latency", "duration", "latency_duration"},
		{"http_status", "http_status", "http_status"},
		{"req_dur_ms", "integer", "latency_duration"},
		{"callback_url", "url", "request_path"},
		{"uri_path", "path", "request_path"},
		{"uid", "string", "user_identifier"},
		{"mode", "enum", "enum"},
	}
	for _, tc := range checks {
		df, ok := findField(rep.DynamicFields, tc.name)
		if !ok {
			t.Errorf("missing dynamic field %s", tc.name)
			continue
		}
		if df.InferredType != tc.typ {
			t.Errorf("field %s InferredType=%s want %s", tc.name, df.InferredType, tc.typ)
		}
		if df.SemanticType != tc.sem {
			t.Errorf("field %s SemanticType=%s want %s", tc.name, df.SemanticType, tc.sem)
		}
		if df.InferredBy != "deterministic" {
			t.Errorf("field %s InferredBy=%s want deterministic", tc.name, df.InferredBy)
		}
	}
}

func TestEnrichWithLLM_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		inner := `{"x_trace_id":{"inferred_meaning":"End-to-end distributed trace UUID","semantic_type":"trace_uuid","confidence":"high","evidence":"UUIDv4 format across gateway requests"},"req_dur_ms":{"inferred_meaning":"Gateway request latency in milliseconds","semantic_type":"duration_ms","confidence":"high","evidence":"Numeric ms timing per HTTP call"}}`
		content := "Here is the schema:\n```json\n" + inner + "\n```"
		fmt.Fprintf(w, `{"id":"c1","model":"test","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":{"total_tokens":42}}`, content)

	}))
	defer srv.Close()

	client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "test", APIKey: "k"})
	base := SchemaReport{
		DynamicFields: []FieldProfile{
			{Name: "x_trace_id", Category: "dynamic", InferredType: "uuid", InferredMeaning: "old", SemanticType: "correlation_id", Confidence: "high", InferredBy: "deterministic"},
			{Name: "req_dur_ms", Category: "dynamic", InferredType: "integer", InferredMeaning: "old2", SemanticType: "latency_duration", Confidence: "high", InferredBy: "deterministic"},
			{Name: "custom_tag", Category: "dynamic", InferredType: "string", InferredMeaning: "Custom log attribute (string)", SemanticType: "string", Confidence: "low", InferredBy: "deterministic"},
		},
	}
	samples := []store.LogRecord{{RelPath: "app.jsonl", LineNum: 1, RawLine: `{"x_trace_id":"550e8400-e29b-41d4-a716-446655440000","req_dur_ms":42}`}}

	enriched, err := EnrichWithLLM(context.Background(), base, samples, client)
	if err != nil {
		t.Fatalf("EnrichWithLLM: %v", err)
	}
	if !enriched.LLMEnriched || enriched.LLMError != "" {
		t.Fatalf("expected LLMEnriched=true and empty LLMError, got %+v", enriched)
	}
	if f, _ := findField(enriched.DynamicFields, "x_trace_id"); f.InferredBy != "llm" || f.SemanticType != "trace_uuid" {
		t.Errorf("x_trace_id not enriched: %+v", f)
	}
	if f, _ := findField(enriched.DynamicFields, "custom_tag"); f.InferredBy != "deterministic" {
		t.Errorf("custom_tag should remain deterministic: %+v", f)
	}
}

func TestEnrichWithLLM_Fallback(t *testing.T) {
	base := SchemaReport{
		DynamicFields: []FieldProfile{
			{Name: "x_trace_id", Category: "dynamic", InferredType: "uuid", InferredMeaning: "baseline meaning", SemanticType: "correlation_id", Confidence: "high", InferredBy: "deterministic"},
		},
	}

	t.Run("http_500", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, "boom")
		}))
		defer srv.Close()
		client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "test"})
		out, err := EnrichWithLLM(context.Background(), base, nil, client)
		if err == nil || out.LLMEnriched || out.LLMError == "" {
			t.Fatalf("expected error and fallback state, got out=%+v err=%v", out, err)
		}
		if out.DynamicFields[0].InferredMeaning != "baseline meaning" || out.DynamicFields[0].InferredBy != "deterministic" {
			t.Errorf("deterministic baseline lost: %+v", out.DynamicFields[0])
		}
	})

	t.Run("malformed_json", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"c1","choices":[{"index":0,"message":{"role":"assistant","content":"not valid json at all"},"finish_reason":"stop"}]}`)
		}))
		defer srv.Close()
		client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "test"})
		out, err := EnrichWithLLM(context.Background(), base, nil, client)
		if err == nil || out.LLMEnriched || out.LLMError == "" {
			t.Fatalf("expected JSON parse error and fallback state, got out=%+v err=%v", out, err)
		}
		if out.DynamicFields[0].InferredMeaning != "baseline meaning" {
			t.Errorf("deterministic baseline lost: %+v", out.DynamicFields[0])
		}
	})

	t.Run("nil_client_and_empty_fields", func(t *testing.T) {
		out, err := EnrichWithLLM(context.Background(), base, nil, nil)
		if err == nil || out.LLMEnriched {
			t.Fatalf("expected nil client error, got out=%+v err=%v", out, err)
		}
		empty := SchemaReport{}
		out2, err2 := EnrichWithLLM(context.Background(), empty, nil, nil)
		if err2 != nil || out2.LLMEnriched {
			t.Fatalf("expected nil error for empty dynamic fields, got out=%+v err=%v", out2, err2)
		}
	})
}

func TestProfileNilEmptyAndTypesEdgeCases(t *testing.T) {
	nilRep := ProfileStore(nil)
	if nilRep.TotalLines != 0 || nilRep.SampledLines != 0 || nilRep.Formats == nil || nilRep.CanonicalFields == nil || nilRep.DynamicFields == nil {
		t.Fatalf("unexpected ProfileStore(nil) report: %+v", nilRep)
	}
	emptyRep := ProfileRecords(nil, store.OverviewReport{})
	if emptyRep.TotalLines != 0 || emptyRep.SampledLines != 0 || len(emptyRep.CanonicalFields) != 0 || len(emptyRep.DynamicFields) != 0 {
		t.Fatalf("unexpected ProfileRecords(nil): %+v", emptyRep)
	}

	prefix := strings.Repeat("a", 78)
	records := []store.LogRecord{
		{Record: makeParsedRecord("jsonl", map[string]any{
			"long_id": prefix + "01", "flag": true, "ratio": 1.25, "nan_str": "NaN", "inf_str": "Inf",
			"created_at": "2025-05-01T10:00:00Z", "ipv6": "2001:db8::1", "status": "ok",
		})},
		{Record: makeParsedRecord("jsonl", map[string]any{
			"long_id": prefix + "02", "flag": false, "ratio": 2.5, "nan_str": "nan", "inf_str": "-Inf",
			"created_at": "2025-05-01T10:00:01Z", "ipv6": "::1", "status": "degraded",
		})},
		{Record: makeParsedRecord("jsonl", map[string]any{
			"long_id": prefix + "03", "flag": true, "ratio": 3.75, "nan_str": "1.0", "inf_str": "2.0",
			"created_at": "2025-05-01T10:00:02Z", "ipv6": "fe80::1", "status": "ok",
		})},
	}

	rep := ProfileRecords(records, store.OverviewReport{})
	longField, ok := findField(rep.DynamicFields, "long_id")
	if !ok || longField.DistinctCount != 3 || longField.InferredType != "string" {
		t.Fatalf("long_id expected distinct=3 type=string, got %+v", longField)
	}
	for _, sv := range longField.SampleValues {
		if len([]rune(sv)) > 80 {
			t.Errorf("sample value exceeded 80 runes: %d", len([]rune(sv)))
		}
	}

	expectations := []struct {
		name, typ, sem, conf string
	}{
		{"flag", "boolean", "boolean", "low"},
		{"ratio", "float", "float", "low"},
		{"nan_str", "string", "string", "low"},
		{"inf_str", "string", "string", "low"},
		{"created_at", "timestamp", "timestamp", "low"},
		{"ipv6", "ip_address", "network_endpoint", "high"},
		{"status", "enum", "status_indicator", "medium"},
	}
	for _, tc := range expectations {
		f, ok := findField(rep.DynamicFields, tc.name)
		if !ok {
			t.Errorf("missing field %s", tc.name)
			continue
		}
		if f.InferredType != tc.typ || f.SemanticType != tc.sem || f.Confidence != tc.conf {
			t.Errorf("field %s got (type=%s sem=%s conf=%s), want (%s %s %s)", tc.name, f.InferredType, f.SemanticType, f.Confidence, tc.typ, tc.sem, tc.conf)
		}
	}
}

func TestEnrichWithLLM_WrapperNoisyProseAndEmptyMatches(t *testing.T) {
	base := SchemaReport{
		DynamicFields: []FieldProfile{
			{Name: "x_trace_id", Category: "dynamic", InferredType: "uuid", InferredMeaning: "baseline", SemanticType: "correlation_id", Confidence: "high", InferredBy: "deterministic"},
		},
	}

	t.Run("wrapped_fields_with_noisy_prose_and_prior_fence", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			content := "Note {unrelated prose}:\n```text\nsome {non-json} fence\n```\nHere is the JSON:\n```json\n" +
				`{"fields":{"x_trace_id":{"inferred_meaning":"Wrapped trace ID","semantic_type":"trace_id","confidence":"high","evidence":"Wrapped format"}}}` +
				"\n```"
			fmt.Fprintf(w, `{"id":"c1","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, content)
		}))
		defer srv.Close()

		client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "test"})
		out, err := EnrichWithLLM(context.Background(), base, nil, client)
		if err != nil || !out.LLMEnriched {
			t.Fatalf("expected wrapped enrichment success, got out=%+v err=%v", out, err)
		}
		if f, _ := findField(out.DynamicFields, "x_trace_id"); f.InferredBy != "llm" || f.InferredMeaning != "Wrapped trace ID" {
			t.Errorf("unexpected field after wrapped enrichment: %+v", f)
		}
	})

	t.Run("unmatched_keys_or_empty_inner_object", func(t *testing.T) {
		for _, payload := range []string{
			`{"other_field":{"inferred_meaning":"ignored","semantic_type":"other","confidence":"high","evidence":"none"}}`,
			`{}`,
			`{"x_trace_id":{}}`,
		} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"id":"c1","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, payload)
			}))
			client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "test"})
			out, err := EnrichWithLLM(context.Background(), base, nil, client)
			srv.Close()
			if err == nil || out.LLMEnriched || out.LLMError == "" {
				t.Errorf("payload %s expected error and LLMEnriched=false, got out=%+v err=%v", payload, out, err)
			}
			if out.DynamicFields[0].InferredBy != "deterministic" || out.DynamicFields[0].InferredMeaning != "baseline" {
				t.Errorf("payload %s mutated deterministic baseline: %+v", payload, out.DynamicFields[0])
			}
		}
	})
}

func makeParsedRecord(format string, fields map[string]any) parser.ParsedRecord {
	return parser.ParsedRecord{Format: format, Fields: fields}
}

func makeTestBatchReport(count int) SchemaReport {
	fields := make([]FieldProfile, count)
	for i := 0; i < count; i++ {
		fields[i] = FieldProfile{
			Name:            fmt.Sprintf("field_%02d", i+1),
			Category:        "dynamic",
			InferredType:    "string",
			PresenceRatio:   0.75,
			SampleValues:    []string{strings.Repeat("v", 90), "val2", "val3", "val4", "val5"},
			InferredMeaning: fmt.Sprintf("baseline_%02d", i+1),
			SemanticType:    "text",
			Confidence:      "low",
			Evidence:        "deterministic baseline",
			InferredBy:      "deterministic",
		}
	}
	return SchemaReport{DynamicFields: fields}
}

func makeTestLongSamples(count int) []store.LogRecord {
	samples := make([]store.LogRecord, count)
	for i := 0; i < count; i++ {
		samples[i] = store.LogRecord{
			RelPath: "app.log",
			LineNum: uint32(i + 1),
			RawLine: fmt.Sprintf("sample_%02d_%s", i+1, strings.Repeat("x", 290)),
		}
	}
	return samples
}

func TestEnrichWithLLMBudget_8KBatching(t *testing.T) {
	budget := config.BudgetForContextWindow(8192)
	report := makeTestBatchReport(20)
	samples := makeTestLongSamples(10)

	var reqCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount++
		rawBody, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if len(rawBody) >= budget.MaxInputBytes {
			t.Errorf("req %d body %d >= MaxInputBytes %d", reqCount, len(rawBody), budget.MaxInputBytes)
		}
		var req llm.ChatRequest
		if err := json.Unmarshal(rawBody, &req); err != nil {
			t.Fatalf("unmarshal req: %v", err)
		}
		if req.MaxTokens <= 0 || req.MaxTokens > 1024 {
			t.Errorf("compact MaxTokens=%d, want (0,1024]", req.MaxTokens)
		}
		up := req.Messages[1].Content
		fIdx := strings.Index(up, "Fields:\n")
		sIdx := strings.Index(up, "\n\nSamples:\n")
		if fIdx < 0 || sIdx <= fIdx {
			t.Fatalf("unexpected prompt: %s", up)
		}
		sampleLines := strings.Split(strings.TrimSpace(up[sIdx+len("\n\nSamples:\n"):]), "\n")
		if len(sampleLines) > budget.SchemaSampleLines {
			t.Errorf("sample lines=%d, want <= %d", len(sampleLines), budget.SchemaSampleLines)
		}
		for _, sl := range sampleLines {
			if idx := strings.Index(sl, "] "); idx >= 0 {
				if rc := utf8.RuneCountInString(sl[idx+2:]); rc > budget.SchemaSampleChars {
					t.Errorf("sample line runes=%d, want <= %d", rc, budget.SchemaSampleChars)
				}
			}
		}
		var sentFields []struct {
			Name         string   `json:"name"`
			SampleValues []string `json:"sample_values"`
		}
		if err := json.Unmarshal([]byte(up[fIdx+len("Fields:\n"):sIdx]), &sentFields); err != nil {
			t.Fatalf("unmarshal fields: %v", err)
		}
		for _, sf := range sentFields {
			if len(sf.SampleValues) > 3 {
				t.Errorf("%s sample_values len=%d, want <= 3", sf.Name, len(sf.SampleValues))
			}
			for _, sv := range sf.SampleValues {
				if rc := utf8.RuneCountInString(sv); rc > 60 {
					t.Errorf("%s sample_value runes=%d, want <= 60", sf.Name, rc)
				}
			}
		}
		guesses := make(map[string]llmFieldGuess, len(sentFields))
		for _, sf := range sentFields {
			guesses[sf.Name] = llmFieldGuess{InferredMeaning: "LLM " + sf.Name, SemanticType: "id", Confidence: "high", Evidence: "batch"}
		}
		b, _ := json.Marshal(guesses)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"c1","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, string(b))
	}))
	defer srv.Close()

	client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "granite4.2:8b"})
	out, err := EnrichWithLLMBudget(context.Background(), report, samples, client, budget)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if reqCount != 3 {
		t.Fatalf("reqCount=%d, want 3", reqCount)
	}
	if !out.LLMEnriched || out.LLMError != "" {
		t.Fatalf("unexpected status: enriched=%v err=%q", out.LLMEnriched, out.LLMError)
	}
	for _, f := range out.DynamicFields {
		if f.InferredBy != "llm" || f.InferredMeaning != "LLM "+f.Name {
			t.Errorf("field %s not enriched: %+v", f.Name, f)
		}
		if len(f.SampleValues) != 5 || utf8.RuneCountInString(f.SampleValues[0]) != 90 {
			t.Errorf("SampleValues mutated for %s", f.Name)
		}
	}
}

func TestEnrichWithLLMBudget_PartialBatchFallback(t *testing.T) {
	budget := config.BudgetForContextWindow(8192)
	report := makeTestBatchReport(20)
	samples := makeTestLongSamples(5)

	var reqCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount++
		if reqCount == 2 {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"error":"simulated batch 2 failure"}`)
			return
		}
		rawBody, _ := io.ReadAll(r.Body)
		var req llm.ChatRequest
		_ = json.Unmarshal(rawBody, &req)
		up := req.Messages[1].Content
		fIdx := strings.Index(up, "Fields:\n")
		sIdx := strings.Index(up, "\n\nSamples:\n")
		var sentFields []struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal([]byte(up[fIdx+len("Fields:\n"):sIdx]), &sentFields)

		guesses := make(map[string]llmFieldGuess, len(sentFields))
		for _, sf := range sentFields {
			guesses[sf.Name] = llmFieldGuess{InferredMeaning: "LLM " + sf.Name, SemanticType: "id", Confidence: "medium", Evidence: "partial"}
		}
		b, _ := json.Marshal(guesses)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"c1","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, string(b))
	}))
	defer srv.Close()

	client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "granite4.2:3b"})
	out, err := EnrichWithLLMBudget(context.Background(), report, samples, client, budget)
	if err != nil {
		t.Fatalf("expected nil error on partial batch success, got: %v", err)
	}
	if reqCount != 3 {
		t.Fatalf("reqCount=%d, want 3", reqCount)
	}
	if !out.LLMEnriched {
		t.Fatalf("expected LLMEnriched=true")
	}
	if !strings.Contains(out.LLMError, "1/3 batches failed") {
		t.Fatalf("expected LLMError to contain '1/3 batches failed', got %q", out.LLMError)
	}
	for i, f := range out.DynamicFields {
		if i >= 8 && i < 16 {
			if f.InferredBy != "deterministic" || f.InferredMeaning != fmt.Sprintf("baseline_%02d", i+1) {
				t.Errorf("batch 2 field %s lost deterministic baseline: %+v", f.Name, f)
			}
		} else {
			if f.InferredBy != "llm" || f.InferredMeaning != "LLM "+f.Name {
				t.Errorf("field %s expected llm enrichment: %+v", f.Name, f)
			}
		}
	}
}

func TestEnrichWithLLMBudget_AllBatchesFail(t *testing.T) {
	budget := config.BudgetForContextWindow(8192)
	report := makeTestBatchReport(20)
	samples := makeTestLongSamples(5)

	var reqCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount++
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"error":"server down"}`)
	}))
	defer srv.Close()

	client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "granite4.2:8b"})
	out, err := EnrichWithLLMBudget(context.Background(), report, samples, client, budget)
	if err == nil {
		t.Fatalf("expected error when all batches fail")
	}
	if reqCount != 3 {
		t.Fatalf("reqCount=%d, want 3", reqCount)
	}
	if out.LLMEnriched || out.LLMError == "" {
		t.Fatalf("expected LLMEnriched=false and non-empty LLMError, got enriched=%v err=%q", out.LLMEnriched, out.LLMError)
	}
	for i, f := range out.DynamicFields {
		if f.InferredBy != "deterministic" || f.InferredMeaning != fmt.Sprintf("baseline_%02d", i+1) {
			t.Errorf("field %s lost deterministic baseline: %+v", f.Name, f)
		}
	}
}

func TestProfileAndEnrichEVTX_8KAnd64KBuckets(t *testing.T) {
	dir := t.TempDir()
	evtxPath := evtxtest.WriteSampleEVTX(t, dir, "Security.evtx")

	st, err := store.Open(evtxPath)
	if err != nil {
		t.Fatalf("store.Open evtx failed: %v", err)
	}
	defer st.Close()

	report := ProfileStore(st)
	if report.TotalLines != 3 || report.SampledLines != 3 {
		t.Fatalf("unexpected counts: total=%d sampled=%d", report.TotalLines, report.SampledLines)
	}
	if report.Formats[parser.FormatEVTX] != 1 {
		t.Fatalf("expected FormatCounts[evtx]=1, got %+v", report.Formats)
	}
	for _, fname := range []string{"event_id", "event_record_id", "channel", "keywords", "TargetUserName", "IpAddress"} {
		if _, ok := findField(report.DynamicFields, fname); !ok {
			t.Fatalf("expected EVTX dynamic field %q in report.DynamicFields", fname)
		}
	}

	for _, ctxWin := range []int{8192, 65536} {
		budget := config.BudgetForContextWindow(ctxWin)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			bodyBytes, _ := io.ReadAll(r.Body)
			if len(bodyBytes) >= budget.MaxInputBytes {
				t.Errorf("ctx=%d request body %d >= MaxInputBytes %d", ctxWin, len(bodyBytes), budget.MaxInputBytes)
			}
			var req struct {
				Messages []struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.Unmarshal(bodyBytes, &req)
			var up string
			for _, m := range req.Messages {
				if m.Role == "user" {
					up = m.Content
				}
			}
			fieldHdr, sampleHdr := "Fields:\n", "\n\nSamples:\n"
			if !strings.Contains(up, fieldHdr) {
				fieldHdr, sampleHdr = "Dynamic fields:\n", "\n\nSample log lines:\n"
			}
			fIdx := strings.Index(up, fieldHdr)
			sIdx := strings.Index(up, sampleHdr)
			var sentFields []struct {
				Name string `json:"name"`
			}
			if fIdx >= 0 && sIdx > fIdx {
				_ = json.Unmarshal([]byte(up[fIdx+len(fieldHdr):sIdx]), &sentFields)
			}
			guesses := make(map[string]llmFieldGuess, len(sentFields))
			for _, sf := range sentFields {
				guesses[sf.Name] = llmFieldGuess{
					InferredMeaning: "EVTX " + sf.Name,
					SemanticType:    "string",
					Confidence:      "high",
					Evidence:        "evtx sample",
				}
			}
			b, _ := json.Marshal(guesses)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"id":"c1","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, string(b))
		}))

		client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "granite4.2:3b"})
		out, err := EnrichWithLLMBudget(context.Background(), report, st.Samples(), client, budget)
		srv.Close()
		if err != nil {
			t.Fatalf("EnrichWithLLMBudget (ctx=%d) failed: %v", ctxWin, err)
		}
		if !out.LLMEnriched {
			t.Fatalf("expected LLMEnriched=true for ctx=%d", ctxWin)
		}
		for _, fname := range []string{"event_id", "keywords", "TargetUserName", "IpAddress"} {
			fp, ok := findField(out.DynamicFields, fname)
			if !ok || fp.InferredBy != "llm" || fp.InferredMeaning != "EVTX "+fname {
				t.Fatalf("ctx=%d field %q not enriched as expected: %+v (ok=%v)", ctxWin, fname, fp, ok)
			}
		}
	}
}

func TestProfileStore_MixedDirectoryWithEVTX(t *testing.T) {
	dir := t.TempDir()
	evtxtest.WriteSampleEVTX(t, dir, "Security.evtx")
	if err := os.WriteFile(filepath.Join(dir, "auth.log"), []byte("<38>1 2026-05-10T14:31:03Z linux01 sshd 2222 - - Failed password for bob from 10.0.0.55\n"), 0o644); err != nil {
		t.Fatalf("write auth.log: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.jsonl"), []byte(`{"timestamp":"2026-05-10T14:30:57Z","level":"warn","service":"auth-gw","x_trace_id":"550e8400-e29b-41d4-a716-446655440000","message":"upstream auth spike"}`+"\n"), 0o644); err != nil {
		t.Fatalf("write app.jsonl: %v", err)
	}

	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open mixed dir failed: %v", err)
	}
	defer st.Close()

	report := ProfileStore(st)
	if report.TotalLines != 5 {
		t.Fatalf("TotalLines = %d, want 5", report.TotalLines)
	}
	if report.Formats[parser.FormatEVTX] != 1 || len(report.Formats) != 3 {
		t.Fatalf("unexpected report.Formats: %+v", report.Formats)
	}
	if _, ok := findField(report.CanonicalFields, "service"); !ok {
		t.Fatalf("expected canonical field service in report.CanonicalFields")
	}
	for _, fname := range []string{"event_id", "TargetUserName", "IpAddress", "x_trace_id"} {
		if _, ok := findField(report.DynamicFields, fname); !ok {
			t.Fatalf("expected dynamic field %q in report.DynamicFields", fname)
		}
	}
}

func TestProfileStore_AccessLogAndCSVTSVMixed(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "access.log"), []byte(
		"192.0.2.10 - - [14/Dec/2026:10:00:00 +0000] \"GET /api/users HTTP/1.1\" 200 128 \"https://example.com/\" \"curl/8.5.0\"\n"+
			"198.51.100.25 - - [14/Dec/2026:10:00:05 +0000] \"POST /api/login HTTP/1.1\" 401 512 \"https://example.com/login\" \"Mozilla/5.0\"\n",
	), 0o644); err != nil {
		t.Fatalf("write access.log: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "events.csv"), []byte(
		"timestamp,level,service,message,region,latency_ms\n"+
			"2026-12-14T10:00:01Z,info,api,started,us-east,12\n"+
			"2026-12-14T10:00:02Z,error,billing,timeout,us-west,950\n",
	), 0o644); err != nil {
		t.Fatalf("write events.csv: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "audit.tsv"), []byte(
		"event_time\tseverity\tcomponent\tactor\n"+
			"2026-12-14T10:00:03Z\tWARN\tiam\talice\n",
	), 0o644); err != nil {
		t.Fatalf("write audit.tsv: %v", err)
	}

	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open failed: %v", err)
	}
	defer st.Close()

	report := ProfileStore(st)
	if report.TotalLines != 5 || report.SampledLines != 5 {
		t.Fatalf("unexpected counts: total=%d sampled=%d", report.TotalLines, report.SampledLines)
	}
	if report.Formats[parser.FormatAccessLog] != 1 || report.Formats[parser.FormatCSV] != 1 || report.Formats[parser.FormatTSV] != 1 {
		t.Fatalf("unexpected Formats: %+v", report.Formats)
	}

	if fpStatus, ok := findField(report.DynamicFields, "status"); !ok || fpStatus.InferredType != "http_status" {
		t.Errorf("expected dynamic field 'status' with http_status, got %+v (ok=%v)", fpStatus, ok)
	}
	if fpIP, ok := findField(report.DynamicFields, "remote_ip"); !ok || fpIP.InferredType != "ip_address" {
		t.Errorf("expected dynamic field 'remote_ip' with ip_address, got %+v (ok=%v)", fpIP, ok)
	}
	if fpRegion, ok := findField(report.DynamicFields, "region"); !ok || fpRegion.InferredType == "" {
		t.Errorf("expected dynamic field 'region' from CSV, got %+v (ok=%v)", fpRegion, ok)
	}
	if _, ok := findField(report.DynamicFields, "actor"); !ok {
		t.Errorf("expected dynamic field 'actor' from TSV")
	}
}

func TestProfileStore_GzipMixedWithEVTXAndAccessLog(t *testing.T) {
	dir := t.TempDir()

	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	_, err := gz.Write([]byte(
		"<38>1 2026-05-10T14:30:59Z host01 sshd 2222 - - Failed password for alice from 192.0.2.5\n" +
			"<38>1 2026-05-10T14:31:01Z host01 sshd 2222 - - Accepted publickey for deploy from 192.0.2.6\n",
	))
	if err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "auth.log.1.gz"), gzBuf.Bytes(), 0o644); err != nil {
		t.Fatalf("write auth.log.1.gz: %v", err)
	}

	if err := os.WriteFile(filepath.Join(dir, "access.log"), []byte(
		"192.0.2.10 - - [10/May/2026:14:31:02 +0000] \"GET /api/health HTTP/1.1\" 200 64 \"-\" \"curl/8.5.0\"\n",
	), 0o644); err != nil {
		t.Fatalf("write access.log: %v", err)
	}
	evtxtest.WriteSampleEVTX(t, dir, "Security.evtx")

	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open failed: %v", err)
	}
	defer st.Close()

	report := ProfileStore(st)
	if report.TotalLines != 6 || report.SampledLines != 6 {
		t.Fatalf("unexpected counts: total=%d sampled=%d", report.TotalLines, report.SampledLines)
	}
	if report.Formats[parser.FormatSyslog5424] != 1 || report.Formats[parser.FormatAccessLog] != 1 || report.Formats[parser.FormatEVTX] != 1 {
		t.Fatalf("unexpected Formats: %+v", report.Formats)
	}
	if _, ok := findField(report.DynamicFields, "status"); !ok {
		t.Errorf("expected dynamic field 'status' from access.log")
	}
	if _, ok := findField(report.DynamicFields, "event_id"); !ok {
		t.Errorf("expected dynamic field 'event_id' from Security.evtx")
	}
}
