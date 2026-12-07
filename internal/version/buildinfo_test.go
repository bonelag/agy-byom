package version

import (
	"encoding/json"
	"runtime"
	"runtime/debug"
	"testing"
)

func buildInfoWith(settings ...debug.BuildSetting) *debug.BuildInfo {
	return &debug.BuildInfo{GoVersion: "go1.26.0", Settings: settings}
}

func TestBuildInfoFromReleaseBinary(t *testing.T) {
	old := BuildOrigin
	t.Cleanup(func() { BuildOrigin = old })
	BuildOrigin = "release"

	bi := buildInfoFrom(buildInfoWith(
		debug.BuildSetting{Key: "vcs.revision", Value: "99d4b41c0ffee"},
		debug.BuildSetting{Key: "vcs.time", Value: "2026-12-06T19:00:00Z"},
		debug.BuildSetting{Key: "vcs.modified", Value: "false"},
	))
	if bi.Version != "v"+Version {
		t.Fatalf("version = %q, want v%s", bi.Version, Version)
	}
	if bi.Origin != "release" {
		t.Fatalf("origin = %q, want release", bi.Origin)
	}
	if bi.GoVersion != "go1.26.0" {
		t.Fatalf("goVersion = %q", bi.GoVersion)
	}
	if bi.OS != runtime.GOOS || bi.Arch != runtime.GOARCH {
		t.Fatalf("os/arch = %s/%s", bi.OS, bi.Arch)
	}
	if bi.VCSRevision != "99d4b41c0ffee" || bi.VCSTime != "2026-12-06T19:00:00Z" {
		t.Fatalf("vcs = %q %q", bi.VCSRevision, bi.VCSTime)
	}
	if bi.VCSModified == nil || *bi.VCSModified {
		t.Fatalf("vcsModified = %v, want false (clean)", bi.VCSModified)
	}
}

func TestBuildInfoDirtySourceBuild(t *testing.T) {
	bi := buildInfoFrom(buildInfoWith(
		debug.BuildSetting{Key: "vcs.revision", Value: "abc1234"},
		debug.BuildSetting{Key: "vcs.modified", Value: "true"},
	))
	if bi.Origin != "source" {
		t.Fatalf("origin = %q, want source (default)", bi.Origin)
	}
	if bi.VCSModified == nil || !*bi.VCSModified {
		t.Fatalf("vcsModified = %v, want true (dirty)", bi.VCSModified)
	}
}

// TestBuildInfoMissingVCSFieldsOmitted pins that a binary built outside a VCS
// checkout (e.g. from a source tarball) omits the vcs* keys entirely instead
// of reporting a misleading vcsModified=false.
func TestBuildInfoMissingVCSFieldsOmitted(t *testing.T) {
	bi := buildInfoFrom(buildInfoWith())
	if bi.VCSRevision != "" || bi.VCSTime != "" || bi.VCSModified != nil {
		t.Fatalf("expected no VCS fields, got %+v", bi)
	}
	b, err := json.Marshal(bi)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"vcsRevision", "vcsTime", "vcsModified"} {
		if _, ok := out[key]; ok {
			t.Fatalf("JSON must omit %q when unknown: %s", key, b)
		}
	}
	for _, key := range []string{"version", "origin", "os", "arch"} {
		if _, ok := out[key]; !ok {
			t.Fatalf("JSON must always carry %q: %s", key, b)
		}
	}
}

// TestBuildInfoWithoutBuildInfo covers debug.ReadBuildInfo returning ok=false
// (e.g. stripped binaries): the identity fields must still be populated.
func TestBuildInfoWithoutBuildInfo(t *testing.T) {
	bi := buildInfoFrom(nil)
	if bi.Version != "v"+Version || bi.Origin != "source" {
		t.Fatalf("identity lost without build info: %+v", bi)
	}
	if bi.OS != runtime.GOOS || bi.Arch != runtime.GOARCH {
		t.Fatalf("os/arch = %s/%s", bi.OS, bi.Arch)
	}
	if bi.GoVersion != "" || bi.VCSRevision != "" || bi.VCSTime != "" || bi.VCSModified != nil {
		t.Fatalf("expected empty optional fields, got %+v", bi)
	}
}

// TestBuildInfoInvalidModifiedFlagIgnored: an unparseable vcs.modified value
// must not fabricate a clean/dirty claim.
func TestBuildInfoInvalidModifiedFlagIgnored(t *testing.T) {
	bi := buildInfoFrom(buildInfoWith(debug.BuildSetting{Key: "vcs.modified", Value: "maybe"}))
	if bi.VCSModified != nil {
		t.Fatalf("vcsModified = %v, want nil for unparseable flag", *bi.VCSModified)
	}
}

func TestCurrentBuildInfoUsesRealBuildInfo(t *testing.T) {
	bi := CurrentBuildInfo()
	if bi.Version != "v"+Version || bi.Origin != BuildOrigin {
		t.Fatalf("identity mismatch: %+v", bi)
	}
	if bi.OS != runtime.GOOS || bi.Arch != runtime.GOARCH {
		t.Fatalf("os/arch = %s/%s", bi.OS, bi.Arch)
	}
}
