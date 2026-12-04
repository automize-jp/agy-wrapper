package updater

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agy-wrapper/src/env"
)

func buildTestZip(t *testing.T, entryName string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(entryName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestIsUpdateCommand(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"--dry-run"}, false},
		{[]string{"update"}, true},
		{[]string{"update", "--yes"}, true},
		{[]string{"update", "--help"}, false},
		{[]string{"update", "-h"}, false},
	}
	for _, tc := range cases {
		if got := IsUpdateCommand(tc.args); got != tc.want {
			t.Fatalf("IsUpdateCommand(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

func TestIsNewerVersion(t *testing.T) {
	cases := []struct {
		cur, lat string
		want     bool
	}{
		{"v1.0.6", "v1.0.7", true},
		{"v1.0.9", "v1.0.10", true},
		{"v1.0.7", "v1.1.0", true},
		{"v1.0.7", "v1.0.7", false},
		{"v1.0.8", "v1.0.7", false},
		{"dev", "v1.0.6", true},
	}
	for _, tc := range cases {
		if got := isNewerVersion(tc.cur, tc.lat); got != tc.want {
			t.Fatalf("isNewerVersion(%q, %q) = %v, want %v", tc.cur, tc.lat, got, tc.want)
		}
	}
}

func TestDetectPlatformAsset_UniversalMachO(t *testing.T) {
	fatPath := filepath.Join(t.TempDir(), "agy-fat")
	fatBytes := make([]byte, 32)
	binary.BigEndian.PutUint32(fatBytes[0:4], 0xcafebabe)
	binary.BigEndian.PutUint32(fatBytes[4:8], 2)
	if err := os.WriteFile(fatPath, fatBytes, 0755); err != nil {
		t.Fatal(err)
	}

	platform, binName, err := detectPlatformAsset(fatPath, "darwin", "amd64")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if platform != "darwin-universal" || binName != "agy" {
		t.Fatalf("got (%q, %q), want (darwin-universal, agy)", platform, binName)
	}
	if !env.HasNativeMagicBytes(fatBytes) {
		t.Fatalf("expected HasNativeMagicBytes to accept Mach-O universal binary")
	}

	javaClass := make([]byte, 16)
	binary.BigEndian.PutUint32(javaClass[0:4], 0xcafebabe)
	binary.BigEndian.PutUint32(javaClass[4:8], 52) // Java 8 class version
	if env.HasNativeMagicBytes(javaClass) {
		t.Fatalf("expected HasNativeMagicBytes to reject Java class header")
	}
}

func TestSelfUpdateWithConfig_UpdatesAndCleansStaleBackups(t *testing.T) {
	newBin := append([]byte("\x7fELF\x00\x00\x00\x00"), []byte(env.WrapperMarker+" NEW_V108")...)
	zipData := buildTestZip(t, "agy", newBin)
	sum := sha256.Sum256(zipData)
	checksums := fmt.Sprintf("%s  agy-wrapper-v1.0.8-linux-amd64.zip\n", hex.EncodeToString(sum[:]))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			http.Redirect(w, r, "/releases/tag/v1.0.8", http.StatusFound)
		case "/releases/download/v1.0.8/checksums.txt":
			_, _ = w.Write([]byte(checksums))
		case "/releases/download/v1.0.8/agy-wrapper-v1.0.8-linux-amd64.zip":
			_, _ = w.Write(zipData)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tmpDir := t.TempDir()
	selfExe := filepath.Join(tmpDir, "agy")
	oldBin := []byte("\x7fELFOLD_WRAPPER")
	if err := os.WriteFile(selfExe, oldBin, 0755); err != nil {
		t.Fatal(err)
	}
	staleOld := selfExe + ".9999.old"
	if err := os.WriteFile(staleOld, []byte("stale"), 0755); err != nil {
		t.Fatal(err)
	}

	cfg := Config{
		LatestURL:       srv.URL + "/releases/latest",
		DownloadBaseURL: srv.URL + "/releases/download",
		HTTPClient:      srv.Client(),
		OS:              "linux",
		Arch:            "amd64",
		CurrentVersion:  "v1.0.7",
	}

	updated, msg, err := SelfUpdateWithConfig(selfExe, cfg)
	if err != nil {
		t.Fatalf("SelfUpdateWithConfig failed: %v", err)
	}
	if !updated || !strings.Contains(msg, "v1.0.7 → v1.0.8") {
		t.Fatalf("unexpected result updated=%v msg=%q", updated, msg)
	}

	got, err := os.ReadFile(selfExe)
	if err != nil || !bytes.Equal(got, newBin) {
		t.Fatalf("updated binary mismatch on disk")
	}
	if _, err := os.Stat(staleOld); !os.IsNotExist(err) {
		t.Fatalf("expected stale .old backup %s to be removed", staleOld)
	}
}

func TestSelfUpdateWithConfig_RejectsChecksumMismatch(t *testing.T) {
	newBin := append([]byte("\x7fELF\x00\x00\x00\x00"), []byte(env.WrapperMarker)...)
	zipData := buildTestZip(t, "agy", newBin)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			http.Redirect(w, r, "/releases/tag/v1.0.8", http.StatusFound)
		case "/releases/download/v1.0.8/checksums.txt":
			_, _ = w.Write([]byte(strings.Repeat("0", 64) + "  agy-wrapper-v1.0.8-linux-amd64.zip\n"))
		case "/releases/download/v1.0.8/agy-wrapper-v1.0.8-linux-amd64.zip":
			_, _ = w.Write(zipData)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	selfExe := filepath.Join(t.TempDir(), "agy")
	orig := []byte("ORIGINAL_WRAPPER")
	if err := os.WriteFile(selfExe, orig, 0755); err != nil {
		t.Fatal(err)
	}

	cfg := Config{
		LatestURL:       srv.URL + "/releases/latest",
		DownloadBaseURL: srv.URL + "/releases/download",
		HTTPClient:      srv.Client(),
		OS:              "linux",
		Arch:            "amd64",
		CurrentVersion:  "v1.0.7",
	}

	updated, _, err := SelfUpdateWithConfig(selfExe, cfg)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") || updated {
		t.Fatalf("expected checksum mismatch error, got updated=%v err=%v", updated, err)
	}
	after, _ := os.ReadFile(selfExe)
	if !bytes.Equal(after, orig) {
		t.Fatalf("original wrapper modified on checksum failure")
	}
}

func TestSelfUpdateWithConfig_RejectsNonWrapperBinary(t *testing.T) {
	badBin := []byte("\x7fELFnot-a-wrapper")
	zipData := buildTestZip(t, "agy", badBin)
	sum := sha256.Sum256(zipData)
	checksums := fmt.Sprintf("%s  agy-wrapper-v1.0.8-linux-amd64.zip\n", hex.EncodeToString(sum[:]))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			http.Redirect(w, r, "/releases/tag/v1.0.8", http.StatusFound)
		case "/releases/download/v1.0.8/checksums.txt":
			_, _ = w.Write([]byte(checksums))
		case "/releases/download/v1.0.8/agy-wrapper-v1.0.8-linux-amd64.zip":
			_, _ = w.Write(zipData)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	selfExe := filepath.Join(t.TempDir(), "agy")
	orig := []byte("ORIGINAL_WRAPPER")
	if err := os.WriteFile(selfExe, orig, 0755); err != nil {
		t.Fatal(err)
	}

	cfg := Config{
		LatestURL:       srv.URL + "/releases/latest",
		DownloadBaseURL: srv.URL + "/releases/download",
		HTTPClient:      srv.Client(),
		OS:              "linux",
		Arch:            "amd64",
		CurrentVersion:  "v1.0.7",
	}

	updated, _, err := SelfUpdateWithConfig(selfExe, cfg)
	if err == nil || !strings.Contains(err.Error(), "wrapper signature") || updated {
		t.Fatalf("expected wrapper validation error, got updated=%v err=%v", updated, err)
	}
}

func TestSelfUpdateWithConfig_SkipsWhenUpToDateOrAhead(t *testing.T) {
	downloadHit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/releases/latest" {
			http.Redirect(w, r, "/releases/tag/v1.0.7", http.StatusFound)
			return
		}
		downloadHit = true
		http.NotFound(w, r)
	}))
	defer srv.Close()

	selfExe := filepath.Join(t.TempDir(), "agy")
	_ = os.WriteFile(selfExe, []byte("WRAPPER"), 0755)

	cfg := Config{
		LatestURL:       srv.URL + "/releases/latest",
		DownloadBaseURL: srv.URL + "/releases/download",
		HTTPClient:      srv.Client(),
		OS:              "linux",
		Arch:            "amd64",
		CurrentVersion:  "v1.0.7",
	}

	updated, msg, err := SelfUpdateWithConfig(selfExe, cfg)
	if err != nil || updated || !strings.Contains(msg, "Already up to date") || downloadHit {
		t.Fatalf("expected up-to-date skip without download, got updated=%v msg=%q err=%v downloadHit=%v", updated, msg, err, downloadHit)
	}
}
