package schema

import (
	"github.com/ersobong/dendro/internal/store"
	"sort"
)

// FieldProfile represents profiling information for a single field.
// The JSON tags are used for serializing the profile.
type FieldProfile struct {
	Name            string   `json:"name"`
	Category        string   `json:"category"`
	Sources         []string `json:"sources,omitempty"`
	PresenceCount   int      `json:"presence_count"`
	PresenceRatio   float64  `json:"presence_ratio"`
	InferredType    string   `json:"inferred_type"`
	DistinctCount   int      `json:"distinct_count"`
	SampleValues    []string `json:"sample_values,omitempty"`
	InferredMeaning string   `json:"inferred_meaning"`
	SemanticType    string   `json:"semantic_type"`
	Confidence      string   `json:"confidence"`
	Evidence        string   `json:"evidence,omitempty"`
	InferredBy      string   `json:"inferred_by"`
}

// SchemaReport aggregates profiling information for an entire schema.
// The JSON tags are used for serializing the report.
type SchemaReport struct {
	TotalLines       int            `json:"total_lines"`
	SampledLines     int            `json:"sampled_lines"`
	Formats          map[string]int `json:"formats"`
	TimestampLayouts []string       `json:"timestamp_layouts"`
	CanonicalFields  []FieldProfile `json:"canonical_fields"`
	DynamicFields    []FieldProfile `json:"dynamic_fields"`
	LLMEnriched      bool           `json:"llm_enriched"`
	LLMError         string         `json:"llm_error,omitempty"`
}

// ProfileStore creates a SchemaReport from a store.Store instance.
// If st is nil, an empty initialized SchemaReport is returned.
func ProfileStore(st *store.Store) SchemaReport {
	if st == nil {
		return SchemaReport{
			Formats:          map[string]int{},
			TimestampLayouts: []string{},
			CanonicalFields:  []FieldProfile{},
			DynamicFields:    []FieldProfile{},
		}
	}
	return ProfileRecords(st.Samples(), st.Overview())
}

// ProfileRecords creates a SchemaReport from a slice of LogRecord and an OverviewReport.
func ProfileRecords(records []store.LogRecord, overview store.OverviewReport) SchemaReport {
	report := SchemaReport{}
	// TotalLines: use overview.TotalLines unless zero and records present.
	if overview.TotalLines == 0 && len(records) > 0 {
		report.TotalLines = len(records)
	} else {
		report.TotalLines = overview.TotalLines
	}
	report.SampledLines = len(records)
	report.Formats = map[string]int{}
	report.TimestampLayouts = []string{}
	report.CanonicalFields = []FieldProfile{}
	report.DynamicFields = []FieldProfile{}

	// Copy format counts from overview if available, otherwise compute from records.
	if len(overview.FormatCounts) > 0 {
		for k, v := range overview.FormatCounts {
			report.Formats[k] = v
		}
	} else {
		for _, rec := range records {
			if rec.Record.Format != "" {
				report.Formats[rec.Record.Format]++
			}
		}
	}

	// Collect unique non-empty timestamp layouts from overview.Files and records.
	layoutSet := map[string]struct{}{}
	for _, f := range overview.Files {
		if f.TimestampLayout != "" {
			layoutSet[f.TimestampLayout] = struct{}{}
		}
	}
	for _, rec := range records {
		if rec.Record.TimestampLayout != "" {
			layoutSet[rec.Record.TimestampLayout] = struct{}{}
		}
	}
	for l := range layoutSet {
		report.TimestampLayouts = append(report.TimestampLayouts, l)
	}
	sort.Strings(report.TimestampLayouts)

	// Populate canonical and dynamic fields using heuristics.
	report.CanonicalFields = profileCanonicalFields(records)
	report.DynamicFields = profileDynamicFields(records)

	return report
}
