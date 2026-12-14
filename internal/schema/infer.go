package schema

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ersobong/dendro/internal/config"
	"github.com/ersobong/dendro/internal/llm"
	"github.com/ersobong/dendro/internal/store"
)

type llmFieldGuess struct {
	InferredMeaning string `json:"inferred_meaning"`
	SemanticType    string `json:"semantic_type"`
	Confidence      string `json:"confidence"`
	Evidence        string `json:"evidence"`
}

// EnrichWithLLM enriches dynamic field profiles using an OpenAI-compatible LLM.
func EnrichWithLLM(ctx context.Context, report SchemaReport, samples []store.LogRecord, client *llm.Client) (SchemaReport, error) {
	return EnrichWithLLMBudget(ctx, report, samples, client, config.BudgetForContextWindow(config.DefaultContextWindow))
}

// EnrichWithLLMBudget enriches dynamic field profiles using an OpenAI-compatible LLM within the provided context budget.
func EnrichWithLLMBudget(ctx context.Context, report SchemaReport, samples []store.LogRecord, client *llm.Client, budget config.ContextBudget) (SchemaReport, error) {
	if len(report.DynamicFields) == 0 {
		return report, nil
	}
	if client == nil {
		err := errors.New("llm client is nil")
		report.LLMEnriched = false
		report.LLMError = err.Error()
		return report, err
	}

	defaults := config.BudgetForContextWindow(config.DefaultContextWindow)
	if budget.SchemaBatchSize <= 0 {
		budget.SchemaBatchSize = defaults.SchemaBatchSize
	}
	if budget.SchemaSampleLines <= 0 {
		budget.SchemaSampleLines = defaults.SchemaSampleLines
	}
	if budget.SchemaSampleChars <= 0 {
		budget.SchemaSampleChars = defaults.SchemaSampleChars
	}
	if budget.ReserveOutputTokens <= 0 {
		budget.ReserveOutputTokens = defaults.ReserveOutputTokens
	}

	compact := budget.ContextWindow > 0 && budget.ContextWindow <= 12288

	var sampleLines []string
	limit := len(samples)
	if limit > budget.SchemaSampleLines {
		limit = budget.SchemaSampleLines
	}
	for i := 0; i < limit; i++ {
		line := truncateSample(strings.TrimSpace(samples[i].RawLine), budget.SchemaSampleChars)
		if line != "" {
			sampleLines = append(sampleLines, fmt.Sprintf("[%s:%d] %s", samples[i].RelPath, samples[i].LineNum, line))
		}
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

	totalBatches := (len(report.DynamicFields) + budget.SchemaBatchSize - 1) / budget.SchemaBatchSize
	var batchErrors []string
	totalEnriched := 0

	for b := 0; b < totalBatches; b++ {
		if err := ctx.Err(); err != nil {
			batchErrors = append(batchErrors, fmt.Sprintf("batch %d: %v", b+1, err))
			break
		}
		start := b * budget.SchemaBatchSize
		end := start + budget.SchemaBatchSize
		if end > len(report.DynamicFields) {
			end = len(report.DynamicFields)
		}
		batchFields := report.DynamicFields[start:end]

		fieldsPayload := make([]compactField, 0, len(batchFields))
		for _, f := range batchFields {
			sv := append([]string(nil), f.SampleValues...)
			if compact {
				if len(sv) > 3 {
					sv = sv[:3]
				}
				for i := range sv {
					sv[i] = truncateSample(sv[i], 60)
				}
			}
			fieldsPayload = append(fieldsPayload, compactField{
				Name:          f.Name,
				InferredType:  f.InferredType,
				PresenceRatio: f.PresenceRatio,
				SampleValues:  sv,
			})
		}

		var fieldsJSON []byte
		var marshalErr error
		if compact {
			fieldsJSON, marshalErr = json.Marshal(fieldsPayload)
		} else {
			fieldsJSON, marshalErr = json.MarshalIndent(fieldsPayload, "", "  ")
		}
		if marshalErr != nil {
			batchErrors = append(batchErrors, fmt.Sprintf("batch %d: failed to marshal fields: %v", b+1, marshalErr))
			continue
		}

		systemPrompt := "You are a log schema analyst. Respond with strict JSON only."
		prompt := fmt.Sprintf(
			"Analyze these dynamic log fields and sample log lines. Return ONLY valid JSON mapping each field name to "+
				"{\"inferred_meaning\": string, \"semantic_type\": string, \"confidence\": \"high\"|\"medium\"|\"low\", \"evidence\": string}.\n\nDynamic fields:\n%s\n\nSample log lines:\n%s",
			string(fieldsJSON),
			strings.Join(sampleLines, "\n"),
		)
		if compact {
			systemPrompt = "Log schema analyst. Reply with strict JSON only."
			prompt = fmt.Sprintf(
				"Infer {\"inferred_meaning\",\"semantic_type\",\"confidence\":\"high\"|\"medium\"|\"low\",\"evidence\"} for each field. Return ONLY JSON keyed by field name.\n\nFields:\n%s\n\nSamples:\n%s",
				string(fieldsJSON),
				strings.Join(sampleLines, "\n"),
			)
		}

		temp := 0.1
		req := llm.ChatRequest{
			Messages: []llm.Message{
				{Role: "system", Content: systemPrompt},
				{Role: "user", Content: prompt},
			},
			Temperature: &temp,
		}
		if budget.ReserveOutputTokens > 0 {
			maxTokens := budget.ReserveOutputTokens
			if compact && maxTokens > 1024 {
				maxTokens = 1024
			}
			req.MaxTokens = maxTokens
		}

		resp, err := client.ChatCompletion(ctx, req)
		if err != nil {
			batchErrors = append(batchErrors, fmt.Sprintf("batch %d: %v", b+1, err))
			continue
		}
		if len(resp.Choices) == 0 {
			batchErrors = append(batchErrors, fmt.Sprintf("batch %d: empty response choices", b+1))
			continue
		}

		rawJSON, ok := extractJSONObject(resp.Choices[0].Message.Content)
		if !ok {
			batchErrors = append(batchErrors, fmt.Sprintf("batch %d: no valid JSON object found in LLM response", b+1))
			continue
		}

		guesses, err := parseLLMGuesses(rawJSON)
		if err != nil {
			batchErrors = append(batchErrors, fmt.Sprintf("batch %d: %v", b+1, err))
			continue
		}

		batchEnriched := 0
		for i := range batchFields {
			g, exists := guesses[batchFields[i].Name]
			if !exists {
				continue
			}
			hasUpdate := false
			if m := strings.TrimSpace(g.InferredMeaning); m != "" {
				batchFields[i].InferredMeaning = m
				hasUpdate = true
			}
			if st := strings.TrimSpace(g.SemanticType); st != "" {
				batchFields[i].SemanticType = st
				hasUpdate = true
			}
			if conf := normalizeConfidence(g.Confidence); conf != "" {
				batchFields[i].Confidence = conf
				hasUpdate = true
			}
			if ev := strings.TrimSpace(g.Evidence); ev != "" {
				batchFields[i].Evidence = ev
				hasUpdate = true
			}
			if hasUpdate {
				batchFields[i].InferredBy = "llm"
				batchEnriched++
			}
		}
		if batchEnriched == 0 {
			batchErrors = append(batchErrors, fmt.Sprintf("batch %d: llm response did not enrich any dynamic fields", b+1))
		}
		totalEnriched += batchEnriched
	}

	if totalEnriched > 0 {
		report.LLMEnriched = true
		if len(batchErrors) > 0 {
			report.LLMError = fmt.Sprintf("partial enrichment (%d/%d batches failed): %s", len(batchErrors), totalBatches, strings.Join(batchErrors, "; "))
			return report, nil
		}
		report.LLMError = ""
		return report, nil
	}

	report.LLMEnriched = false
	if len(batchErrors) > 0 {
		report.LLMError = strings.Join(batchErrors, "; ")
	} else {
		report.LLMError = "llm response did not enrich any dynamic fields"
	}
	return report, errors.New(report.LLMError)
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
