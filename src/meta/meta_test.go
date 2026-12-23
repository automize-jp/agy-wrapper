package meta

import (
	"crypto/sha256"
	"encoding/hex"
	"runtime"
	"testing"

	"agy-wrapper/src/prompt"
)

func TestRuntimePlatform(t *testing.T) {
	platform := RuntimePlatform()
	if runtime.GOOS == "darwin" && platform != "macos" {
		t.Fatalf("expected macos for darwin, got %s", platform)
	}
	if runtime.GOOS == "linux" && platform != "linux" {
		t.Fatalf("expected linux for linux, got %s", platform)
	}
	if runtime.GOOS == "windows" && platform != "windows" {
		t.Fatalf("expected windows for windows, got %s", platform)
	}
}

func TestPromptsMatch(t *testing.T) {
	tests := []struct {
		name     string
		stored   map[string]string
		current  map[string]string
		expected bool
	}{
		{
			name:     "Both empty",
			stored:   map[string]string{},
			current:  map[string]string{},
			expected: true,
		},
		{
			name:     "Stored empty but current has values",
			stored:   map[string]string{},
			current:  map[string]string{"grill-me": "hash1"},
			expected: false,
		},
		{
			name:     "Hash mismatch",
			stored:   map[string]string{"grill-me": "hash1"},
			current:  map[string]string{"grill-me": "hash2"},
			expected: false,
		},
		{
			name:     "Exact match",
			stored:   map[string]string{"grill-me": "hash1"},
			current:  map[string]string{"grill-me": "hash1"},
			expected: true,
		},
		{
			name:     "Stored has extra keys but current matches all required",
			stored:   map[string]string{"grill-me": "hash1", "plan": "hash2"},
			current:  map[string]string{"grill-me": "hash1"},
			expected: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := PromptsMatch(tc.stored, tc.current)
			if got != tc.expected {
				t.Fatalf("PromptsMatch() = %v, expected %v", got, tc.expected)
			}
		})
	}
}

func TestGetTargetPromptsSHA256(t *testing.T) {
	prompts := GetTargetPromptsSHA256([]string{"grill-me"})
	hash, ok := prompts["grill-me"]
	if !ok || len(hash) != 64 {
		t.Fatalf("expected 64-char hex sha256 for grill-me, got: %s", hash)
	}
}

func TestGetTargetStringPatchesSHA256(t *testing.T) {
	patches := GetTargetStringPatchesSHA256()
	hash, ok := patches["disable-play-logging"]
	if !ok || len(hash) != 64 {
		t.Fatalf("expected 64-char hex sha256 for disable-play-logging, got: %s", hash)
	}
}

func TestPromptsMatchForVersions(t *testing.T) {
	platform := RuntimePlatform()
	v1Fixed, err := prompt.LoadFixedPromptForVersion(platform, "grill-me", "")
	if err != nil {
		t.Fatal(err)
	}
	v2Fixed, err := prompt.LoadFixedPromptForVersion(platform, "grill-me", "v2")
	if err != nil {
		t.Fatal(err)
	}
	hashBytes := func(b []byte) string {
		s := sha256.Sum256(b)
		return hex.EncodeToString(s[:])
	}
	v1Hash := hashBytes(v1Fixed)
	v2Hash := hashBytes(v2Fixed)

	if !PromptsMatchForVersions(map[string]string{"grill-me": v2Hash}, map[string]string{"grill-me": "v2"}, []string{"grill-me"}) {
		t.Fatalf("expected v2 hash to match v2 version")
	}
	if PromptsMatchForVersions(map[string]string{"grill-me": v1Hash}, map[string]string{"grill-me": "v2"}, []string{"grill-me"}) {
		t.Fatalf("expected v1 hash not to match v2 version")
	}
	if !PromptsMatchForVersions(map[string]string{"grill-me": v1Hash}, map[string]string{"grill-me": ""}, []string{"grill-me"}) {
		t.Fatalf("expected v1 hash to match unversioned")
	}
	if !PromptsMatchForVersions(map[string]string{"grill-me": v1Hash}, nil, []string{"grill-me"}) {
		t.Fatalf("expected nil versions map to fall back to unversioned")
	}
	if PromptsMatchForVersions(map[string]string{"grill-me": v2Hash}, map[string]string{"grill-me": ""}, []string{"grill-me"}) {
		t.Fatalf("expected v2 hash not to match unversioned")
	}
}
