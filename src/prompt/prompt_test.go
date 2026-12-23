package prompt

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestParsePromptFileVersion(t *testing.T) {
	cases := []struct {
		name    string
		isFixed bool
		wantVer string
		wantNum int
		wantHas bool
		wantOK  bool
	}{
		{"grill-me.md", false, "", 0, false, true},
		{"grill-me.v2.md", false, "v2", 2, true, true},
		{"grill-me.v10.md", false, "v10", 10, true, true},
		{"grill-me.fixed.md", false, "", 0, false, false},
		{"grill-me.v2.fixed.md", false, "", 0, false, false},
		{"grill-me.original.md", false, "", 0, false, false},
		{"grill-me.v.md", false, "", 0, false, false},
		{"grill-me.vabc.md", false, "", 0, false, false},
		{"grill-me.fixed.md", true, "", 0, false, true},
		{"grill-me.v2.fixed.md", true, "v2", 2, true, true},
		{"grill-me.v2.md", true, "", 0, false, false},
	}

	for _, tc := range cases {
		ver, num, hasVer, ok := parsePromptFileVersion(tc.name, "grill-me", tc.isFixed)
		if ok != tc.wantOK || ver != tc.wantVer || num != tc.wantNum || hasVer != tc.wantHas {
			t.Fatalf("parsePromptFileVersion(%q, fixed=%v) = (%q,%d,%v,%v), want (%q,%d,%v,%v)",
				tc.name, tc.isFixed, ver, num, hasVer, ok, tc.wantVer, tc.wantNum, tc.wantHas, tc.wantOK)
		}
	}
}

func TestLoadPromptVersionsAndFallbackAllPlatforms(t *testing.T) {
	const want163SHA = "a379a1ee39b89499aae9a7d4b8963112a812d59469169ba3760927bbe36ed9b2"
	const want161SHA = "d855075efcf1506bfe5d91a9c8dbb561e520e0ba0ef44e74e32678d089a43c3c"

	for _, platform := range []string{"linux", "macos", "windows"} {
		upstream, err := LoadPromptVersions(platform, "grill-me")
		if err != nil {
			t.Fatalf("[%s] LoadPromptVersions failed: %v", platform, err)
		}
		if len(upstream) != 2 || upstream[0].Version != "v2" || upstream[1].Version != "" {
			t.Fatalf("[%s] expected [v2, \"\"], got %+v", platform, []string{upstream[0].Version, upstream[1].Version})
		}
		sumV2 := sha256.Sum256(upstream[0].Data)
		if got := hex.EncodeToString(sumV2[:]); got != want163SHA {
			t.Fatalf("[%s] grill-me.v2.md sha256 = %s, want %s", platform, got, want163SHA)
		}
		sumBase := sha256.Sum256(upstream[1].Data)
		if got := hex.EncodeToString(sumBase[:]); got != want161SHA {
			t.Fatalf("[%s] grill-me.md sha256 = %s, want %s", platform, got, want161SHA)
		}

		fixed, err := LoadFixedPromptVersions(platform, "grill-me")
		if err != nil {
			t.Fatalf("[%s] LoadFixedPromptVersions failed: %v", platform, err)
		}
		if len(fixed) != 2 || fixed[0].Version != "v2" || fixed[1].Version != "" {
			t.Fatalf("[%s] expected fixed [v2, \"\"], got %d entries", platform, len(fixed))
		}

		gotV2, err := LoadFixedPromptForVersion(platform, "grill-me", "v2")
		if err != nil || !bytes.Equal(gotV2, fixed[0].Data) {
			t.Fatalf("[%s] LoadFixedPromptForVersion(v2) did not return v2 fixed prompt: err=%v", platform, err)
		}

		gotFallback, err := LoadFixedPromptForVersion(platform, "grill-me", "v99")
		if err != nil || !bytes.Equal(gotFallback, fixed[1].Data) {
			t.Fatalf("[%s] LoadFixedPromptForVersion(v99) did not fall back to unversioned fixed prompt: err=%v", platform, err)
		}
	}
}

func TestLoadPromptVersions_NumericDescendingOrderFromDisk(t *testing.T) {
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tmpDir := t.TempDir()
	dir := filepath.Join(tmpDir, "prompts", "linux")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "grill-me.v10.md"), []byte("<GRILL_ME>v10</GRILL_ME>"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	variants, err := LoadPromptVersions("linux", "grill-me")
	if err != nil {
		t.Fatalf("LoadPromptVersions failed: %v", err)
	}
	if len(variants) < 3 {
		t.Fatalf("expected at least 3 variants (v10, v2, \"\"), got %d", len(variants))
	}
	if variants[0].Version != "v10" || variants[1].Version != "v2" || variants[2].Version != "" {
		t.Fatalf("expected descending numeric order [v10, v2, \"\"], got [%s, %s, %s]",
			variants[0].Version, variants[1].Version, variants[2].Version)
	}
}
