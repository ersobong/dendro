package schema

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"dendro/internal/llm"
	"dendro/internal/store"
)

type llmFieldGuess struct {
	InferredMeaning string `json:"inferred_meaning"`
	SemanticType    string `json:"semantic_type"`
	Confidence      string `json:"confidence"`
	Evidence        string `json:"evidence"`
}

// EnrichWithLLM enriches dynamic field profiles using an OpenAI-compatible LLM.
func EnrichWithLLM(ctx context.Context, report SchemaReport, samples []store.LogRecord, client *llm.Client) (SchemaReport, error) {
	if len(report.DynamicFields) == 0 {
		return report, nil
	}
	if client == nil {
		err := errors.New("llm client is nil")
		report.LLMEnriched = false
		report.LLMError = err.Error()
		return report, err
	}

	dynamicCopy := make([]FieldProfile, len(report.DynamicFields))
	copy(dynamicCopy, report.DynamicFields)
	report.DynamicFields = dynamicCopy

	type compactField struct {
		Name          string   `json:"name"`
		InferredType  string   `json:"inferred_type"`
		PresenceRatio float64  `json:"presence_ratio"`
		SampleValues  []string `json:"sample_values,omitempty"`
	}
	fieldsPayload := make([]compactField, 0, len(report.DynamicFields))
	for _, f := range report.DynamicFields {
		fieldsPayload = append(fieldsPayload, compactField{
			Name:          f.Name,
			InferredType:  f.InferredType,
			PresenceRatio: f.PresenceRatio,
			SampleValues:  f.SampleValues,
		})
	}
	fieldsJSON, _ := json.Marshal(fieldsPayload)

	var sampleLines []string
	limit := len(samples)
	if limit > 8 {
		limit = 8
	}
	for i := 0; i < limit; i++ {
		line := truncateSample(strings.TrimSpace(samples[i].RawLine), 240)
		if line != "" {
			sampleLines = append(sampleLines, fmt.Sprintf("[%s:%d] %s", samples[i].RelPath, samples[i].LineNum, line))
		}
	}

	prompt := fmt.Sprintf(
		"Analyze these dynamic log fields and sample log lines. Return ONLY valid JSON mapping each field name to "+
			"{\"inferred_meaning\": string, \"semantic_type\": string, \"confidence\": \"high\"|\"medium\"|\"low\", \"evidence\": string}.\n\n"+"\nDynamic fields:\n%s\n\nSample log lines:\n%s",
		string(fieldsJSON),
		strings.Join(sampleLines, "\n"),
	)

	temp := 0.1
	resp, err := client.ChatCompletion(ctx, llm.ChatRequest{
		Messages: []llm.Message{
			{Role: "system", Content: "You are a log schema analyst. Respond with strict JSON only."},
			{Role: "user", Content: prompt},
		},
		Temperature: &temp,
	})
	if err != nil {
		report.LLMEnriched = false
		report.LLMError = err.Error()
		return report, err
	}

	rawJSON, ok := extractJSONObject(resp.Choices[0].Message.Content)
	if !ok {
		err = errors.New("no valid JSON object found in LLM response")
		report.LLMEnriched = false
		report.LLMError = err.Error()
		return report, err
	}

	guesses, err := parseLLMGuesses(rawJSON)
	if err != nil {
		report.LLMEnriched = false
		report.LLMError = err.Error()
		return report, err
	}

	enrichedCount := 0
	for i := range report.DynamicFields {
		g, exists := guesses[report.DynamicFields[i].Name]
		if !exists {
			continue
		}
		hasUpdate := false
		if m := strings.TrimSpace(g.InferredMeaning); m != "" {
			report.DynamicFields[i].InferredMeaning = m
			hasUpdate = true
		}
		if st := strings.TrimSpace(g.SemanticType); st != "" {
			report.DynamicFields[i].SemanticType = st
			hasUpdate = true
		}
		if conf := normalizeConfidence(g.Confidence); conf != "" {
			report.DynamicFields[i].Confidence = conf
			hasUpdate = true
		}
		if ev := strings.TrimSpace(g.Evidence); ev != "" {
			report.DynamicFields[i].Evidence = ev
			hasUpdate = true
		}
		if hasUpdate {
			report.DynamicFields[i].InferredBy = "llm"
			enrichedCount++
		}
	}
	if enrichedCount == 0 {
		err = errors.New("llm response did not enrich any dynamic fields")
		report.LLMEnriched = false
		report.LLMError = err.Error()
		return report, err
	}
	report.LLMEnriched = true
	report.LLMError = ""
	return report, nil
}

func normalizeConfidence(c string) string {
	switch strings.ToLower(strings.TrimSpace(c)) {
	case "high", "medium", "low":
		return strings.ToLower(strings.TrimSpace(c))
	default:
		return ""
	}
}

func decodeFirstJSONObject(s string) (string, bool) {
	trimmed := strings.TrimSpace(s)
	if !strings.HasPrefix(trimmed, "{") {
		return "", false
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	var m map[string]any
	if err := dec.Decode(&m); err != nil || len(m) == 0 {
		return "", false
	}
	end := int(dec.InputOffset())
	if end <= 0 || end > len(trimmed) {
		return "", false
	}
	return strings.TrimSpace(trimmed[:end]), true
}

func extractJSONObject(content string) (string, bool) {
	rest := content
	for {
		openIdx := strings.Index(rest, "```")
		if openIdx < 0 {
			break
		}
		afterOpen := rest[openIdx+3:]
		closeIdx := strings.Index(afterOpen, "```")
		if closeIdx < 0 {
			break
		}
		block := afterOpen[:closeIdx]
		if nl := strings.IndexByte(block, '\n'); nl >= 0 {
			block = block[nl+1:]
		}
		if obj, ok := decodeFirstJSONObject(block); ok {
			return obj, true
		}
		rest = afterOpen[closeIdx+3:]
	}

	for i := 0; i < len(content); i++ {
		if content[i] == '{' {
			if obj, ok := decodeFirstJSONObject(content[i:]); ok {
				return obj, true
			}
		}
	}
	return "", false
}

func parseLLMGuesses(raw string) (map[string]llmFieldGuess, error) {
	var wrapped struct {
		Fields map[string]llmFieldGuess `json:"fields"`
	}
	if err := json.Unmarshal([]byte(raw), &wrapped); err == nil && len(wrapped.Fields) > 0 {
		return wrapped.Fields, nil
	}
	var direct map[string]llmFieldGuess
	if err := json.Unmarshal([]byte(raw), &direct); err != nil {
		return nil, fmt.Errorf("invalid schema JSON from LLM: %w", err)
	}
	if len(direct) == 0 {
		return nil, errors.New("empty schema mapping from LLM")
	}
	return direct, nil
}
