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
		line := strings.TrimSpace(samples[i].RawLine)
		if len(line) > 240 {
			line = line[:237] + "..."
		}
		if line != "" {
			sampleLines = append(sampleLines, fmt.Sprintf("[%s:%d] %s", samples[i].RelPath, samples[i].LineNum, line))
		}
	}

	prompt := fmt.Sprintf(
		"Analyze these dynamic log fields and sample log lines. Return ONLY valid JSON mapping each field name to "+
			"{\"inferred_meaning\": string, \"semantic_type\": string, \"confidence\": \"high\"|\"medium\"|\"low\", \"evidence\": string}.\n\n"+"Dynamic fields:\n%s\n\nSample log lines:\n%s",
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

	rawJSON, err := extractJSONObject(resp.Choices[0].Message.Content)
	if err != nil {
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

	for i := range report.DynamicFields {
		g, ok := guesses[report.DynamicFields[i].Name]
		if !ok {
			continue
		}
		if strings.TrimSpace(g.InferredMeaning) != "" {
			report.DynamicFields[i].InferredMeaning = strings.TrimSpace(g.InferredMeaning)
		}
		if strings.TrimSpace(g.SemanticType) != "" {
			report.DynamicFields[i].SemanticType = strings.TrimSpace(g.SemanticType)
		}
		if conf := normalizeConfidence(g.Confidence); conf != "" {
			report.DynamicFields[i].Confidence = conf
		}
		if strings.TrimSpace(g.Evidence) != "" {
			report.DynamicFields[i].Evidence = strings.TrimSpace(g.Evidence)
		}
		report.DynamicFields[i].InferredBy = "llm"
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

func extractJSONObject(content string) (string, error) {
	trimmed := strings.TrimSpace(content)
	if strings.Contains(trimmed, "```") {
		startFence := strings.Index(trimmed, "```")
		rest := trimmed[startFence+3:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
		}
		if endFence := strings.Index(rest, "```"); endFence >= 0 {
			trimmed = strings.TrimSpace(rest[:endFence])
		}
	}
	start := strings.IndexByte(trimmed, '{')
	end := strings.LastIndexByte(trimmed, '}')
	if start < 0 || end <= start {
		return "", errors.New("no JSON object found in LLM response")
	}
	return trimmed[start : end+1], nil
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
