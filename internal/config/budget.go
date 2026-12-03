package config

import (
	"strings"
	"unicode"
)

// DefaultContextWindowForModel returns a default context window size and source string
// based on the model identifier. The source string indicates whether the value
// was derived from a heuristic based on the model name or from the default.
func DefaultContextWindowForModel(model string) (tokens int, source string) {
	// Normalize to lower case for matching.
	lower := strings.ToLower(model)
	// Split on delimiters: -, _, :, /, ., and whitespace.
	tokensList := strings.FieldsFunc(lower, func(r rune) bool {
		if r == '-' || r == '_' || r == ':' || r == '/' || r == '.' {
			return true
		}
		if unicode.IsSpace(r) {
			return true
		}
		return false
	})
	// Check for known tokens.
	for _, tok := range tokensList {
		if tok == "3b" || tok == "7b" || tok == "8b" || tok == "mini" || strings.HasPrefix(tok, "granite") || strings.HasPrefix(tok, "phi") {
			return SmallContextWindow, "model_heuristic"
		}
	}
	return DefaultContextWindow, "default"
}

// EffectiveContextWindow returns the effective context window size and the source
// string indicating how the value was determined.
func (c Config) EffectiveContextWindow() (int, string) {
	if c.ContextWindow > 0 {
		if c.ContextWindowSource != "" {
			return c.ContextWindow, c.ContextWindowSource
		}
		return c.ContextWindow, "manual"
	}
	return DefaultContextWindowForModel(c.Model)
}

// ContextBudget represents various limits and budgets for a given context window.
type ContextBudget struct {
	ContextWindow           int
	ReserveOutputTokens     int
	MaxInputBytes           int
	SchemaBatchSize         int
	SchemaSampleLines       int
	SchemaSampleChars       int
	QueryDefaultLimit       int
	QueryMaxLimit           int
	ContextMaxLines         int
	ContextMaxWindowResults int
	MaxLinePreviewRunes     int
}

// BudgetForContextWindow returns a ContextBudget based on the provided token count.
func BudgetForContextWindow(tokens int) ContextBudget {
	if tokens <= 0 {
		tokens = DefaultContextWindow
	} else if tokens < MinContextWindow {
		tokens = MinContextWindow
	}
	// Reserve output tokens: min(2048, tokens/4)
	reserve := 2048
	if tokens/4 < reserve {
		reserve = tokens / 4
	}
	var maxInputBytes int
	if tokens <= 12288 {
		maxInputBytes = ((tokens - reserve) * 11) / 5
	} else {
		maxInputBytes = (tokens - reserve) * 3
	}

	// Tiered limits based on token count.
	var sbSize, sLines, sChars, qDef, qMax, cLines, cWin, mPreview int
	switch {
	case tokens <= 12288:
		sbSize = 8
		sLines = 3
		sChars = 180
		qDef = 15
		qMax = 25
		cLines = 10
		cWin = 25
		mPreview = 200
	case tokens > 12288 && tokens < 32768:
		sbSize = 16
		sLines = 5
		sChars = 300
		qDef = 30
		qMax = 50
		cLines = 15
		cWin = 35
		mPreview = 350
	default: // tokens >= 32768
		sbSize = 30
		sLines = 8
		sChars = 400
		qDef = 50
		qMax = 100
		cLines = 25
		cWin = 50
		mPreview = 500
	}

	return ContextBudget{
		ContextWindow:           tokens,
		ReserveOutputTokens:     reserve,
		MaxInputBytes:           maxInputBytes,
		SchemaBatchSize:         sbSize,
		SchemaSampleLines:       sLines,
		SchemaSampleChars:       sChars,
		QueryDefaultLimit:       qDef,
		QueryMaxLimit:           qMax,
		ContextMaxLines:         cLines,
		ContextMaxWindowResults: cWin,
		MaxLinePreviewRunes:     mPreview,
	}
}

// Budget returns the ContextBudget for the effective context window of the config.
func (c Config) Budget() ContextBudget {
	tokens, _ := c.EffectiveContextWindow()
	return BudgetForContextWindow(tokens)
}
