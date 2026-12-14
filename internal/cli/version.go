package cli

import (
	_ "embed"
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
)

//go:embed VERSION
var embeddedVersion string

var (
	Version     = ""
	BuildNumber = "local"
	Branch      = ""
	Commit      = ""
	BuildDate   = ""
)

var readBuildInfo = debug.ReadBuildInfo

type BuildMetadata struct {
	Version   string `json:"version"`
	Build     string `json:"build"`
	Branch    string `json:"branch,omitempty"`
	Commit    string `json:"commit"`
	BuildDate string `json:"build_date"`
	GoVersion string `json:"go_version"`
}

func CurrentBuildInfo() BuildMetadata {
	v := strings.TrimSpace(Version)
	b := strings.TrimSpace(BuildNumber)
	if b == "" {
		b = "local"
	}
	br := strings.TrimSpace(Branch)
	c := strings.TrimSpace(Commit)
	d := strings.TrimSpace(BuildDate)
	goVer := runtime.Version()

	if info, ok := readBuildInfo(); ok && info != nil {
		if v == "" {
			if mv := strings.TrimSpace(info.Main.Version); mv != "" && mv != "(devel)" {
				v = mv
			}
		}
		if info.GoVersion != "" {
			goVer = info.GoVersion
		}
		var vcsRev, vcsTime, vcsMod string
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				vcsRev = s.Value
			case "vcs.time":
				vcsTime = s.Value
			case "vcs.modified":
				vcsMod = s.Value
			}
		}
		if c == "" && vcsRev != "" {
			rev := vcsRev
			if len(rev) > 7 {
				rev = rev[:7]
			}
			if vcsMod == "true" {
				rev += "-dirty"
			}
			c = rev
		}
		if d == "" && vcsTime != "" {
			d = vcsTime
		}
	}

	if v == "" {
		v = strings.TrimSpace(embeddedVersion)
	}
	if v == "" {
		v = "unknown"
	}
	if c == "" {
		c = "unknown"
	}
	if d == "" {
		d = "unknown"
	}

	return BuildMetadata{
		Version:   v,
		Build:     b,
		Branch:    br,
		Commit:    c,
		BuildDate: d,
		GoVersion: goVer,
	}
}

func FormatVersion(meta BuildMetadata) string {
	if meta.Branch != "" {
		return fmt.Sprintf("dendro %s (build %s, branch %s, commit %s, built %s)", meta.Version, meta.Build, meta.Branch, meta.Commit, meta.BuildDate)
	}
	return fmt.Sprintf("dendro %s (build %s, commit %s, built %s)", meta.Version, meta.Build, meta.Commit, meta.BuildDate)
}
