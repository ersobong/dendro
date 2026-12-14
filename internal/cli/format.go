package cli

import (
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/ersobong/dendro/internal/parser"
	"github.com/ersobong/dendro/internal/schema"
	"github.com/ersobong/dendro/internal/store"
)

func formatTime(t time.Time) string {
	if t.IsZero() {
		return "n/a"
	}
	return t.Format(time.RFC3339)
}

func printOverview(w io.Writer, ov store.OverviewReport) {
	fmt.Fprintln(w, "Overview:")
	fmt.Fprintf(w, "  Total files: %d\n", ov.TotalFiles)
	fmt.Fprintf(w, "  Total lines: %d\n", ov.TotalLines)
	fmt.Fprintf(w, "  Time range: %s to %s\n", formatTime(ov.MinTimestamp), formatTime(ov.MaxTimestamp))
	fmt.Fprintf(w, "  Formats: %v\n", keys(ov.FormatCounts))
	fmt.Fprintf(w, "  Levels: %v\n", severityKeys(ov.SeverityCounts))
}

func printFiles(w io.Writer, files []store.FileOverview) {
	fmt.Fprintln(w, "Files:")
	for _, f := range files {
		fmt.Fprintf(w, "  %s (%s) %d lines, %s-%s\n", f.RelPath, f.Format, f.LineCount, formatTime(f.MinTimestamp), formatTime(f.MaxTimestamp))
	}
}

func printSchema(w io.Writer, rep schema.SchemaReport) {
	fmt.Fprintln(w, "Canonical Fields:")
	for _, fp := range rep.CanonicalFields {
		fmt.Fprintf(w, "  %s (%s) %s\n", fp.Name, fp.InferredType, fp.InferredMeaning)
	}

	fmt.Fprintln(w, "\nDynamic Fields:")
	for _, fp := range rep.DynamicFields {
		fmt.Fprintf(w, "  %s (%s) presence: %.2f%%, meaning: %s, semantic: %s, confidence: %s, inferred_by: %s\n", fp.Name, fp.InferredType, fp.PresenceRatio*100, fp.InferredMeaning, fp.SemanticType, fp.Confidence, fp.InferredBy)
		if len(fp.SampleValues) > 0 {
			fmt.Fprintf(w, "    samples: %v\n", fp.SampleValues)
		}
	}
}

func keys(m map[string]int) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func severityKeys(m map[parser.Severity]int) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, string(k))
	}
	sort.Strings(ks)
	out := make([]string, 0, len(ks))
	for _, k := range ks {
		out = append(out, fmt.Sprintf("%s:%d", k, m[parser.Severity(k)]))
	}
	return out
}
