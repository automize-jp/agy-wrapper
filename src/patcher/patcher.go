package patcher

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"agy-wrapper/src/env"
	"agy-wrapper/src/parser"
	"agy-wrapper/src/prompt"
)

func GetBinaryVersion(binPath string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, "--version")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func sameNonLinkeditMachOLayout(realData, origData []byte) bool {
	realInfo, errReal := parser.ParseBinary(realData)
	origInfo, errOrig := parser.ParseBinary(origData)
	if errReal != nil || errOrig != nil {
		return false
	}
	if realInfo.Format != origInfo.Format || (realInfo.Format != "macho" && realInfo.Format != "macho32") {
		return false
	}

	filterCore := func(segs []parser.Segment) []parser.Segment {
		var out []parser.Segment
		for _, s := range segs {
			if s.Name != "__LINKEDIT" {
				out = append(out, s)
			}
		}
		return out
	}

	a := filterCore(realInfo.Segments)
	b := filterCore(origInfo.Segments)
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

type backupStatus int

const (
	backupValid backupStatus = iota
	backupDifferentBuild
	backupCorrupted
)

// knownLegacyFixedPromptSHA256 tracks trimmed SHA-256 hashes of historically shipped .fixed prompts
// (e.g., grill-me.fixed.md from commit 6b0fe5e) so upgrades can distinguish old patches from
// upstream prompt changes.
var knownLegacyFixedPromptSHA256 = map[string][]string{
	"grill-me": {
		"be443a50f4450124574565a4e7e51132c5d5d6c940e5ebad8f2b4708773e580f",
	},
}

func isKnownLegacyFixedPrompt(toolName string, extracted []byte) bool {
	hashes := knownLegacyFixedPromptSHA256[toolName]
	if len(hashes) == 0 {
		return false
	}
	sum := sha256.Sum256(extracted)
	got := hex.EncodeToString(sum[:])
	for _, want := range hashes {
		if got == want {
			return true
		}
	}
	return false
}

// PatchResult records the applied/verified fixed prompt hash and matched upstream version per tool.
type PatchResult struct {
	PromptSHA256   map[string]string
	PromptVersions map[string]string
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func findMatchingUpstreamPrompt(data []byte, variants []prompt.PromptVariant) (prompt.PromptVariant, int, int, bool) {
	for _, v := range variants {
		if idx := bytes.Index(data, v.Data); idx >= 0 {
			return v, idx, idx + len(v.Data), true
		}
	}
	if len(variants) == 0 {
		return prompt.PromptVariant{}, -1, -1, false
	}
	start, end, _ := FindPrompt(data, variants[0].Data)
	return prompt.PromptVariant{}, start, end, false
}

func findMatchingFixedPrompt(extracted []byte, variants []prompt.PromptVariant) (prompt.PromptVariant, bool) {
	for _, v := range variants {
		if bytes.Equal(extracted, v.Data) {
			return v, true
		}
	}
	return prompt.PromptVariant{}, false
}

func formatVersionLabel(version string) string {
	if version == "" {
		return "default"
	}
	return version
}

func classifyBackupWithPrompts(realPath, origPath string, realData, origData []byte, storedList [][]byte) (backupStatus, string) {
	// 1. Size or Mach-O core segment layout check (ad-hoc codesign shrinks __LINKEDIT)
	if len(origData) != len(realData) && !sameNonLinkeditMachOLayout(realData, origData) {
		return backupDifferentBuild, fmt.Sprintf("size mismatch: backup is %d bytes, target binary is %d bytes (different agy build)", len(origData), len(realData))
	}

	// 2. Pristine prompt check (accept any known upstream prompt version)
	hasPristine := false
	for _, stored := range storedList {
		if _, _, origExact := FindPrompt(origData, stored); origExact {
			hasPristine = true
			break
		}
	}
	if !hasPristine {
		return backupCorrupted, "backup binary does not contain the pristine unpatched prompt (file may be corrupted or already patched)"
	}

	// 3. Executable version check
	realVer, errReal := GetBinaryVersion(realPath)
	origVer, errOrig := GetBinaryVersion(origPath)
	if errReal == nil && errOrig == nil && realVer != "" && origVer != "" {
		if realVer != origVer {
			return backupDifferentBuild, fmt.Sprintf("version mismatch: backup version '%s' does not match target binary version '%s'", origVer, realVer)
		}
	}

	return backupValid, ""
}

func classifyBackup(realPath, origPath string, realData, origData, stored []byte) (backupStatus, string) {
	return classifyBackupWithPrompts(realPath, origPath, realData, origData, [][]byte{stored})
}

func ValidateBackup(realPath, origPath string, realData, origData, stored []byte) (bool, string) {
	status, reason := classifyBackup(realPath, origPath, realData, origData, stored)
	return status == backupValid, reason
}

func FindPrompt(data []byte, stored []byte) (int, int, bool) {
	idx := bytes.Index(data, stored)
	if idx >= 0 {
		return idx, idx + len(stored), true
	}

	openTag := []byte("<GRILL_ME>")
	closeTag := []byte("</GRILL_ME>")
	s := bytes.Index(data, openTag)
	if s >= 0 {
		e := bytes.Index(data[s:], closeTag)
		if e >= 0 {
			return s, s + e + len(closeTag), false
		}
	}

	lines := bytes.Split(stored, []byte("\n"))
	var filteredLines [][]byte
	for _, l := range lines {
		if len(bytes.TrimSpace(l)) > 0 {
			filteredLines = append(filteredLines, l)
		}
	}
	if len(filteredLines) == 0 {
		return -1, -1, false
	}

	firstLine := filteredLines[0]
	var positions []int
	searchPos := 0
	for {
		p := bytes.Index(data[searchPos:], firstLine)
		if p < 0 {
			break
		}
		positions = append(positions, searchPos+p)
		searchPos += p + 1
	}

	for i := 1; i < len(filteredLines) && len(positions) > 1; i++ {
		prefix := bytes.Join(filteredLines[:i+1], []byte("\n"))
		var newPositions []int
		for _, p := range positions {
			if p+len(prefix) <= len(data) && bytes.Equal(data[p:p+len(prefix)], prefix) {
				newPositions = append(newPositions, p)
			}
		}
		positions = newPositions
	}

	if len(positions) == 1 {
		start := positions[0]
		end := start
		limit := start + 200000
		if limit > len(data) {
			limit = len(data)
		}
		for end < limit && (data[end] >= 0x20 || data[end] == '\n' || data[end] == '\r' || data[end] == '\t') {
			end++
		}
		return start, end, false
	}

	return -1, -1, false
}

// preparePatchSource checks whether realData is clean upstream, already patched, or has an
// unknown upstream prompt. When already patched and a same-build backup exists, it restores
// from originalPath before patching; when the backup is missing or from a different build,
// it falls back to realData (and removes the stale backup unless dryRun is true) without ever
// overwriting originalPath with a patched binary.
func preparePatchSource(
	realPath, originalPath string,
	realData []byte,
	info *parser.BinaryInfo,
	tools []string,
	dryRun bool,
	p func(string, ...any),
) ([]byte, *parser.BinaryInfo, bool, error) {
	platform := info.Platform()
	needsRestore := false
	var firstStoredList [][]byte

	for _, toolName := range tools {
		upstreamVariants, err := prompt.LoadPromptVersions(platform, toolName)
		if err != nil {
			return nil, nil, false, err
		}
		fixedVariants, err := prompt.LoadFixedPromptVersions(platform, toolName)
		if err != nil {
			return nil, nil, false, err
		}
		if firstStoredList == nil {
			for _, v := range upstreamVariants {
				firstStoredList = append(firstStoredList, v.Data)
			}
		}
		_, start, end, exact := findMatchingUpstreamPrompt(realData, upstreamVariants)
		if start == -1 {
			return nil, nil, false, fmt.Errorf("[%s] Prompt not found in binary (possibly modified or corrupted)", toolName)
		}
		if !exact {
			extracted := realData[start:end]
			if _, ok := findMatchingFixedPrompt(extracted, fixedVariants); !ok && !isKnownLegacyFixedPrompt(toolName, extracted) {
				return nil, nil, false, fmt.Errorf("[%s] Upstream prompt has changed (matches neither pristine prompt nor known patched prompt); refusing to patch", toolName)
			}
			needsRestore = true
		}
	}

	for _, rep := range StringReplacements {
		if bytes.Contains(realData, []byte(rep.New)) {
			needsRestore = true
		}
	}

	if !needsRestore {
		p("Target binary is unpatched (clean upstream binary).")
		if !dryRun {
			p("Force creating backup → %s", originalPath)
			if err := os.WriteFile(originalPath, realData, 0755); err != nil {
				return nil, nil, false, fmt.Errorf("failed to create backup %s: %w", originalPath, err)
			}
		}
		buf := make([]byte, len(realData))
		copy(buf, realData)
		return buf, info, false, nil
	}

	p("Existing patch detected in target binary. Checking backup %s...", originalPath)
	if _, errStat := os.Stat(originalPath); os.IsNotExist(errStat) {
		p("Warning: backup '%s' does not exist; proceeding without restore (will not create backup from patched binary).", originalPath)
		buf := make([]byte, len(realData))
		copy(buf, realData)
		return buf, info, true, nil
	}

	origData, errOrig := os.ReadFile(originalPath)
	if errOrig != nil {
		return nil, nil, false, fmt.Errorf("failed to read backup %s: %w", originalPath, errOrig)
	}

	status, reason := classifyBackupWithPrompts(realPath, originalPath, realData, origData, firstStoredList)
	switch status {
	case backupCorrupted:
		return nil, nil, false, fmt.Errorf("backup '%s' is invalid (%s).\nCannot safely restore and re-patch.\nTo recover:\n  1. Run update directly on target binary: %s update\n  2. Or download a fresh upstream binary to replace %s", originalPath, reason, realPath, realPath)
	case backupDifferentBuild:
		p("Warning: backup '%s' is from a different agy build (%s). Skipping restore.", originalPath, reason)
		if dryRun {
			p("DRY RUN — would remove stale backup → %s", originalPath)
		} else if err := os.Remove(originalPath); err != nil {
			p("Warning: failed to remove stale backup %s: %v", originalPath, err)
		} else {
			p("Removed stale backup → %s", originalPath)
		}
		buf := make([]byte, len(realData))
		copy(buf, realData)
		return buf, info, true, nil
	}

	origInfo, err := parser.ParseBinary(origData)
	if err != nil {
		return nil, nil, false, fmt.Errorf("failed to parse backup binary: %w", err)
	}
	for _, toolName := range tools {
		origVariants, err := prompt.LoadPromptVersions(origInfo.Platform(), toolName)
		if err != nil {
			return nil, nil, false, err
		}
		if _, _, _, origExact := findMatchingUpstreamPrompt(origData, origVariants); !origExact {
			return nil, nil, false, fmt.Errorf("[%s] Backup binary %s does not contain pristine prompt", toolName, originalPath)
		}
	}

	p("Valid backup verified (%s). Restoring clean binary before patching...", originalPath)
	buf := make([]byte, len(origData))
	copy(buf, origData)
	return buf, origInfo, false, nil
}

// SwapExecutable atomically replaces realPath with tmpPath using a 2-phase rename.
func SwapExecutable(tmpPath, realPath string) error {
	// 2-phase swap: Windows allows renaming a running executable to .old
	oldPath := fmt.Sprintf("%s.%d.old", realPath, os.Getpid())
	_ = os.Remove(oldPath)

	if err := os.Rename(realPath, oldPath); err != nil {
		if errDirect := os.Rename(tmpPath, realPath); errDirect != nil {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("failed to replace %s: %w", realPath, errDirect)
		}
		return nil
	}

	if err := os.Rename(tmpPath, realPath); err != nil {
		_ = os.Rename(oldPath, realPath)
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed to move patched binary into %s: %w", realPath, err)
	}
	_ = os.Remove(oldPath)
	return nil
}

// PatchBinary unifies checking, dry-run simulation, and applying the prompt patches to the binary.
func PatchBinary(binaryPath string, dryRun bool) (string, error) {
	_, out, err := PatchBinaryWithResult(binaryPath, dryRun)
	return out, err
}

// PatchBinaryWithResult behaves like PatchBinary and also returns the applied prompt versions and SHA-256 hashes.
func PatchBinaryWithResult(binaryPath string, dryRun bool) (PatchResult, string, error) {
	result := PatchResult{
		PromptSHA256:   make(map[string]string),
		PromptVersions: make(map[string]string),
	}
	var out strings.Builder
	p := func(format string, a ...any) {
		out.WriteString(fmt.Sprintf(format+"\n", a...))
	}

	realPath, err := filepath.EvalSymlinks(binaryPath)
	if err != nil {
		realPath = binaryPath
	}
	originalPath := realPath + ".original"

	p("════════════════════════════════════════════════════════════")
	p("Binary: %s", realPath)

	realData, err := os.ReadFile(realPath)
	if err != nil {
		return result, out.String(), fmt.Errorf("failed to read binary from %s: %w", realPath, err)
	}

	p("Size: %.1f MB", float64(len(realData))/1e6)

	if env.IsWrapperBytes(realData) {
		return result, out.String(), fmt.Errorf("refusing to patch agy-wrapper binary")
	}

	info, err := parser.ParseBinary(realData)
	if err != nil {
		return result, out.String(), fmt.Errorf("failed to parse binary: %w", err)
	}

	platform := info.Platform()
	p("Format: %s, %d segments, %d rodata region(s)", strings.ToUpper(info.Format), len(info.Segments), len(info.RodataRegions))
	p("Platform: %s", platform)

	tools := []string{"grill-me"}
	p("Auto-discovered tools to patch: %s", strings.Join(tools, ", "))

	buf, info, fallbackFromTarget, err := preparePatchSource(realPath, originalPath, realData, info, tools, dryRun, p)
	if err != nil {
		return result, out.String(), err
	}
	platform = info.Platform()

	for _, toolName := range tools {
		p("\n[%s] Processing tool...", toolName)

		upstreamVariants, err := prompt.LoadPromptVersions(platform, toolName)
		if err != nil {
			return result, out.String(), err
		}
		fixedVariants, err := prompt.LoadFixedPromptVersions(platform, toolName)
		if err != nil {
			return result, out.String(), err
		}

		matched, start, end, exact := findMatchingUpstreamPrompt(buf, upstreamVariants)
		if start == -1 {
			return result, out.String(), fmt.Errorf("[%s] Internal error: prompt missing from patch source", toolName)
		}
		extracted := buf[start:end]
		var fixed []byte
		if !exact {
			if !fallbackFromTarget {
				return result, out.String(), fmt.Errorf("[%s] Internal error: pristine prompt missing from clean patch source", toolName)
			}
			if fv, ok := findMatchingFixedPrompt(extracted, fixedVariants); ok {
				result.PromptVersions[toolName] = fv.Version
				result.PromptSHA256[toolName] = sha256Hex(fv.Data)
				p("[%s] Already patched with target prompt (%s) ✓", toolName, formatVersionLabel(fv.Version))
				continue
			}
			if !isKnownLegacyFixedPrompt(toolName, extracted) {
				return result, out.String(), fmt.Errorf("[%s] Internal error: unrecognized prompt in fallback patch source", toolName)
			}
			fixed, err = prompt.LoadFixedPromptForVersion(platform, toolName, "")
			if err != nil {
				return result, out.String(), err
			}
			result.PromptVersions[toolName] = ""
			result.PromptSHA256[toolName] = sha256Hex(fixed)
			p("[%s] Legacy patched prompt detected (%d bytes at offset 0x%x); updating to target prompt (default)...", toolName, len(extracted), start)
		} else {
			fixed, err = prompt.LoadFixedPromptForVersion(platform, toolName, matched.Version)
			if err != nil {
				return result, out.String(), err
			}
			result.PromptVersions[toolName] = matched.Version
			result.PromptSHA256[toolName] = sha256Hex(fixed)
			p("[%s] Matched upstream prompt version: %s", toolName, formatVersionLabel(matched.Version))
			p("[%s] Found %d bytes at offset 0x%x", toolName, len(extracted), start)
			p("[%s] SHA256: %s", toolName, sha256Hex(extracted))
			p("[%s] Checksum OK ✓", toolName)
		}

		logMsg, err := ApplyContent(buf, info, start, end, fixed, dryRun)
		out.WriteString(logMsg)
		if err != nil {
			return result, out.String(), fmt.Errorf("[%s] Failed to apply patch: %w", toolName, err)
		}
	}

	for _, rep := range StringReplacements {
		p("\n[%s] Processing string replacement...", rep.Name)
		_, logMsg, err := replaceStringInPlace(buf, info, rep.Old, rep.New, dryRun)
		out.WriteString(logMsg)
		if err != nil {
			return result, out.String(), fmt.Errorf("[%s] Failed to apply string replacement: %w", rep.Name, err)
		}
	}

	if dryRun {
		p("\nDRY RUN — no changes written.")
		return result, out.String(), nil
	}

	if bytes.Equal(buf, realData) {
		p("\nBinary is already up to date. No changes written.")
		return result, out.String(), nil
	}

	p("\nWriting %s...", realPath)
	tmpPath := realPath + ".patching"
	if err := os.WriteFile(tmpPath, buf, 0755); err != nil {
		return result, out.String(), fmt.Errorf("failed to write patched binary to %s: %w", tmpPath, err)
	}

	signLog, err := SignMachOFile(info.Format, tmpPath)
	out.WriteString(signLog)
	if err != nil {
		_ = os.Remove(tmpPath)
		return result, out.String(), err
	}

	if err := SwapExecutable(tmpPath, realPath); err != nil {
		return result, out.String(), err
	}
	p("Done ✓")

	return result, out.String(), nil
}
