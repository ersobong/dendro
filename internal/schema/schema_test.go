package schema

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"dendro/internal/config"
	"dendro/internal/llm"
	"dendro/internal/store"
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
