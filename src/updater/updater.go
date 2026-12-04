package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"agy-wrapper/src/env"
	"agy-wrapper/src/patcher"
)

// Version is the wrapper version; overridden at release build time via -ldflags.
var Version = "v1.0.7"

const (
	ReleaseLatestURL       = "https://github.com/automize-jp/agy-wrapper/releases/latest"
	ReleaseDownloadBaseURL = "https://github.com/automize-jp/agy-wrapper/releases/download"
	maxDownloadBytes       = 64 * 1024 * 1024
)

// Config configures wrapper self-update lookups and downloads.
type Config struct {
	LatestURL       string
	DownloadBaseURL string
	HTTPClient      *http.Client
	OS              string
	Arch            string
	CurrentVersion  string
}

// DefaultConfig returns production defaults for GitHub Releases self-update.
func DefaultConfig() Config {
	return Config{
		LatestURL:       ReleaseLatestURL,
		DownloadBaseURL: ReleaseDownloadBaseURL,
		HTTPClient:      &http.Client{Timeout: 30 * time.Second},
		OS:              runtime.GOOS,
		Arch:            runtime.GOARCH,
		CurrentVersion:  Version,
	}
}

// IsUpdateCommand reports whether CLI arguments invoke `agy update` (excluding help flags).
func IsUpdateCommand(args []string) bool {
	if len(args) == 0 || args[0] != "update" {
		return false
	}
	for _, arg := range args[1:] {
		if arg == "-h" || arg == "--help" {
			return false
		}
	}
	return true
}

// SelfUpdate checks GitHub Releases for a newer agy-wrapper and replaces selfExe when available.
func SelfUpdate(selfExe string) (bool, string, error) {
	return SelfUpdateWithConfig(selfExe, DefaultConfig())
}

// SelfUpdateWithConfig performs wrapper self-update using the provided Config.
func SelfUpdateWithConfig(selfExe string, cfg Config) (bool, string, error) {
	cleanupOldBackups(selfExe)

	platform, binName, err := detectPlatformAsset(selfExe, cfg.OS, cfg.Arch)
	if err != nil {
		return false, "", err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}

	latestTag, err := fetchLatestTag(ctx, client, cfg.LatestURL)
	if err != nil {
		return false, "", fmt.Errorf("failed to resolve latest wrapper release: %w", err)
	}

	if !isNewerVersion(cfg.CurrentVersion, latestTag) {
		return false, fmt.Sprintf("[AGY Wrapper] Already up to date (%s, latest: %s) ✓\n", cfg.CurrentVersion, latestTag), nil
	}

	archiveName := fmt.Sprintf("agy-wrapper-%s-%s.zip", latestTag, platform)
	baseURL := strings.TrimRight(cfg.DownloadBaseURL, "/")

	checksumBytes, err := downloadBytes(ctx, client, fmt.Sprintf("%s/%s/checksums.txt", baseURL, latestTag))
	if err != nil {
		return false, "", fmt.Errorf("failed to download checksums.txt: %w", err)
	}

	expectedSHA, err := parseChecksums(checksumBytes, archiveName)
	if err != nil {
		return false, "", err
	}

	zipBytes, err := downloadBytes(ctx, client, fmt.Sprintf("%s/%s/%s", baseURL, latestTag, archiveName))
	if err != nil {
		return false, "", fmt.Errorf("failed to download %s: %w", archiveName, err)
	}

	if err := verifySHA256(zipBytes, expectedSHA); err != nil {
		return false, "", err
	}

	newBin, err := extractBinaryFromZip(zipBytes, binName)
	if err != nil {
		return false, "", err
	}

	if err := installWrapperBinary(selfExe, cfg.OS, newBin); err != nil {
		return false, "", err
	}

	return true, fmt.Sprintf("[AGY Wrapper] Updated %s → %s (%s) ✓\n", cfg.CurrentVersion, latestTag, platform), nil
}

func cleanupOldBackups(selfExe string) {
	matches, err := filepath.Glob(selfExe + ".*.old")
	if err != nil {
		return
	}
	for _, m := range matches {
		_ = os.Remove(m)
	}
}

func detectPlatformAsset(selfExe, goos, goarch string) (string, string, error) {
	switch goos {
	case "darwin":
		if isUniversalMachO(selfExe) {
			return "darwin-universal", "agy", nil
		}
		if goarch == "amd64" || goarch == "arm64" {
			return "darwin-" + goarch, "agy", nil
		}
	case "linux":
		if goarch == "amd64" || goarch == "arm64" {
			return "linux-" + goarch, "agy", nil
		}
	case "windows":
		if goarch == "amd64" {
			return "windows-amd64", "agy.exe", nil
		}
	}
	return "", "", fmt.Errorf("unsupported wrapper platform: %s/%s", goos, goarch)
}

func isUniversalMachO(filePath string) bool {
	f, err := os.Open(filePath)
	if err != nil {
		return false
	}
	defer f.Close()

	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false
	}
	be := binary.BigEndian.Uint32(magic[:])
	return be == 0xcafebabe || be == 0xcafebabf
}

func fetchLatestTag(ctx context.Context, client *http.Client, latestURL string) (string, error) {
	noRedirectClient := *client
	noRedirectClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestURL, nil)
	if err != nil {
		return "", err
	}

	resp, err := noRedirectClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	targetPath := resp.Request.URL.Path
	if loc := resp.Header.Get("Location"); loc != "" && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		parsed, err := url.Parse(loc)
		if err != nil {
			return "", fmt.Errorf("invalid redirect URL %q: %w", loc, err)
		}
		targetPath = parsed.Path
	} else if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}

	tag := path.Base(strings.TrimRight(targetPath, "/"))
	if !strings.HasPrefix(tag, "v") || strings.Contains(tag, "..") || tag == "latest" {
		return "", fmt.Errorf("could not parse release tag from URL path %q", targetPath)
	}
	return tag, nil
}

func downloadBytes(ctx context.Context, client *http.Client, targetURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d for %s", resp.StatusCode, targetURL)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDownloadBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxDownloadBytes {
		return nil, fmt.Errorf("download exceeds %d byte limit", maxDownloadBytes)
	}
	return data, nil
}

func parseChecksums(data []byte, archiveName string) (string, error) {
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 2 && fields[1] == archiveName {
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", fmt.Errorf("checksum entry not found for %s", archiveName)
}

func verifySHA256(data []byte, expectedHex string) error {
	sum := sha256.Sum256(data)
	actual := hex.EncodeToString(sum[:])
	if !strings.EqualFold(actual, expectedHex) {
		return fmt.Errorf("checksum mismatch: expected %s, got %s", expectedHex, actual)
	}
	return nil
}

func extractBinaryFromZip(zipData []byte, binaryName string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipData), int64(len(zipData)))
	if err != nil {
		return nil, fmt.Errorf("invalid release archive: %w", err)
	}

	for _, f := range zr.File {
		if f.FileInfo().IsDir() || filepath.Base(f.Name) != binaryName {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		binBytes, err := io.ReadAll(io.LimitReader(rc, maxDownloadBytes+1))
		_ = rc.Close()
		if err != nil {
			return nil, err
		}
		if len(binBytes) > maxDownloadBytes {
			return nil, fmt.Errorf("extracted binary exceeds %d byte limit", maxDownloadBytes)
		}
		if !env.IsWrapperBytes(binBytes) || !env.HasNativeMagicBytes(binBytes) {
			return nil, errors.New("downloaded binary failed wrapper signature validation")
		}
		return binBytes, nil
	}
	return nil, fmt.Errorf("binary %s not found in release archive", binaryName)
}

func installWrapperBinary(selfExe, goos string, binBytes []byte) error {
	tmpPath := selfExe + ".updating"
	if err := os.WriteFile(tmpPath, binBytes, 0755); err != nil {
		return fmt.Errorf("failed to stage updated wrapper: %w", err)
	}

	if goos == "darwin" {
		if _, err := patcher.SignMachOFile("macho", tmpPath); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
	}

	if err := patcher.SwapExecutable(tmpPath, selfExe); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func parseSemver(v string) ([3]int, bool) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(v), "v")
	if idx := strings.IndexAny(trimmed, "-+"); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) != 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

func isNewerVersion(current, latest string) bool {
	if current == "" || current == "dev" {
		return latest != ""
	}
	curVer, curOk := parseSemver(current)
	latVer, latOk := parseSemver(latest)
	if !curOk || !latOk {
		return latest != current
	}
	for i := 0; i < 3; i++ {
		if latVer[i] != curVer[i] {
			return latVer[i] > curVer[i]
		}
	}
	return false
}
