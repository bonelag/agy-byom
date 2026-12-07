package version

import (
	"runtime"
	"runtime/debug"
)

// BuildOrigin identifies how the binary was produced. Release builds override
// it at link time:
//
//	-ldflags="-X agy-byom/internal/version.BuildOrigin=release"
//
// Local `go build` / `make build` keep the default so self-built binaries are
// distinguishable from official GitHub release binaries in bug reports.
var BuildOrigin = "source"

// BuildInfo is the self-reported identity of a running binary, surfaced by
// `agy-byom doctor` so bug reports can tell official releases apart from
// self-built (possibly dirty) source checkouts.
type BuildInfo struct {
	Version     string `json:"version"`
	Origin      string `json:"origin"` // "release" or "source"
	GoVersion   string `json:"goVersion,omitempty"`
	OS          string `json:"os"`
	Arch        string `json:"arch"`
	VCSRevision string `json:"vcsRevision,omitempty"`
	VCSTime     string `json:"vcsTime,omitempty"`
	VCSModified *bool  `json:"vcsModified,omitempty"`
}

// CurrentBuildInfo reports the identity of the running binary, including the
// VCS stamp Go embeds automatically when building from a git checkout.
func CurrentBuildInfo() BuildInfo {
	bi, _ := debug.ReadBuildInfo()
	return buildInfoFrom(bi)
}

// buildInfoFrom is the testable core of CurrentBuildInfo: it accepts a nil
// *debug.BuildInfo (stripped binaries, source tarballs) and still reports the
// identity fields. Unknown VCS data is omitted, never fabricated.
func buildInfoFrom(bi *debug.BuildInfo) BuildInfo {
	out := BuildInfo{
		Version: "v" + Version,
		Origin:  BuildOrigin,
		OS:      runtime.GOOS,
		Arch:    runtime.GOARCH,
	}
	if bi == nil {
		return out
	}
	out.GoVersion = bi.GoVersion
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			out.VCSRevision = s.Value
		case "vcs.time":
			out.VCSTime = s.Value
		case "vcs.modified":
			switch s.Value {
			case "true":
				dirty := true
				out.VCSModified = &dirty
			case "false":
				clean := false
				out.VCSModified = &clean
			}
		}
	}
	return out
}
