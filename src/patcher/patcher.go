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

func ValidateBackup(realPath, origPath string, realData, origData, stored []byte) (bool, string) {
	// 1. Size or Mach-O core segment layout check (ad-hoc codesign shrinks __LINKEDIT)
	if len(origData) != len(realData) && !sameNonLinkeditMachOLayout(realData, origData) {
		return false, fmt.Sprintf("size mismatch: backup is %d bytes, target binary is %d bytes (different agy build)", len(origData), len(realData))
	}

	// 2. Pristine prompt check
	_, _, origExact := FindPrompt(origData, stored)
	if !origExact {
		return false, "backup binary does not contain the pristine unpatched prompt (file may be corrupted or already patched)"
	}

	// 3. Executable version check
	realVer, errReal := GetBinaryVersion(realPath)
	origVer, errOrig := GetBinaryVersion(origPath)
	if errReal == nil && errOrig == nil && realVer != "" && origVer != "" {
		if realVer != origVer {
			return false, fmt.Sprintf("version mismatch: backup version '%s' does not match target binary version '%s'", origVer, realVer)
		}
	}

	return true, ""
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

// preparePatchSource checks whether realData is clean upstream or already patched;
// when already patched, it always validates and restores from originalPath BEFORE any patch runs.
func preparePatchSource(
	realPath, originalPath string,
	realData []byte,
	info *parser.BinaryInfo,
	tools []string,
	dryRun bool,
	p func(string, ...any),
) ([]byte, *parser.BinaryInfo, error) {
	platform := info.Platform()
	needsRestore := false
	var firstStored []byte

	for _, toolName := range tools {
		stored, err := prompt.LoadPromptFile(platform, toolName, "")
		if err != nil {
			return nil, nil, err
		}
		if firstStored == nil {
			firstStored = stored
		}
		start, _, exact := FindPrompt(realData, stored)
		if start == -1 {
			return nil, nil, fmt.Errorf("[%s] Prompt not found in binary (possibly modified or corrupted)", toolName)
		}
		if !exact {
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
				return nil, nil, fmt.Errorf("failed to create backup %s: %w", originalPath, err)
			}
		}
		buf := make([]byte, len(realData))
		copy(buf, realData)
		return buf, info, nil
	}

	p("Existing patch detected in target binary. Checking backup %s...", originalPath)
	if _, errStat := os.Stat(originalPath); os.IsNotExist(errStat) {
		return nil, nil, fmt.Errorf("target binary '%s' is already patched, but backup '%s' does not exist.\nCannot safely restore and re-patch.\nTo recover:\n  1. Run update directly on target binary: %s update\n  2. Or download a fresh upstream binary to replace %s", realPath, originalPath, realPath, realPath)
	}

	origData, errOrig := os.ReadFile(originalPath)
	if errOrig != nil {
		return nil, nil, fmt.Errorf("failed to read backup %s: %w", originalPath, errOrig)
	}

	ok, reason := ValidateBackup(realPath, originalPath, realData, origData, firstStored)
	if !ok {
		return nil, nil, fmt.Errorf("backup '%s' is invalid (%s).\nCannot safely restore and re-patch.\nTo recover:\n  1. Run update directly on target binary: %s update\n  2. Or download a fresh upstream binary to replace %s", originalPath, reason, realPath, realPath)
	}

	origInfo, err := parser.ParseBinary(origData)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to parse backup binary: %w", err)
	}
	for _, toolName := range tools {
		stored, err := prompt.LoadPromptFile(origInfo.Platform(), toolName, "")
		if err != nil {
			return nil, nil, err
		}
		if _, _, origExact := FindPrompt(origData, stored); !origExact {
			return nil, nil, fmt.Errorf("[%s] Backup binary %s does not contain pristine prompt", toolName, originalPath)
		}
	}

	p("Valid backup verified (%s). Restoring clean binary before patching...", originalPath)
	buf := make([]byte, len(origData))
	copy(buf, origData)
	return buf, origInfo, nil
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
		return out.String(), fmt.Errorf("failed to read binary from %s: %w", realPath, err)
	}

	p("Size: %.1f MB", float64(len(realData))/1e6)

	if env.IsWrapperBytes(realData) {
		return out.String(), fmt.Errorf("refusing to patch agy-wrapper binary")
	}

	info, err := parser.ParseBinary(realData)
	if err != nil {
		return out.String(), fmt.Errorf("failed to parse binary: %w", err)
	}

	platform := info.Platform()
	p("Format: %s, %d segments, %d rodata region(s)", strings.ToUpper(info.Format), len(info.Segments), len(info.RodataRegions))
	p("Platform: %s", platform)

	tools := []string{"grill-me"}
	p("Auto-discovered tools to patch: %s", strings.Join(tools, ", "))

	buf, info, err := preparePatchSource(realPath, originalPath, realData, info, tools, dryRun, p)
	if err != nil {
		return out.String(), err
	}
	platform = info.Platform()

	for _, toolName := range tools {
		p("\n[%s] Processing tool...", toolName)

		stored, err := prompt.LoadPromptFile(platform, toolName, "")
		if err != nil {
			return out.String(), err
		}

		fixed, err := prompt.LoadPromptFile(platform, toolName, ".fixed")
		if err != nil {
			return out.String(), err
		}

		start, end, exact := FindPrompt(buf, stored)
		if start == -1 || !exact {
			return out.String(), fmt.Errorf("[%s] Internal error: pristine prompt missing from clean patch source", toolName)
		}

		extracted := buf[start:end]
		h := sha256.Sum256(extracted)
		p("[%s] Found %d bytes at offset 0x%x", toolName, len(extracted), start)
		p("[%s] SHA256: %s", toolName, hex.EncodeToString(h[:]))
		p("[%s] Checksum OK ✓", toolName)

		logMsg, err := ApplyContent(buf, info, start, end, fixed, dryRun)
		out.WriteString(logMsg)
		if err != nil {
			return out.String(), fmt.Errorf("[%s] Failed to apply patch: %w", toolName, err)
		}
	}

	for _, rep := range StringReplacements {
		p("\n[%s] Processing string replacement...", rep.Name)
		_, logMsg, err := replaceStringInPlace(buf, info, rep.Old, rep.New, dryRun)
		out.WriteString(logMsg)
		if err != nil {
			return out.String(), fmt.Errorf("[%s] Failed to apply string replacement: %w", rep.Name, err)
		}
	}

	if dryRun {
		p("\nDRY RUN — no changes written.")
		return out.String(), nil
	}

	if bytes.Equal(buf, realData) {
		p("\nBinary is already up to date. No changes written.")
		return out.String(), nil
	}

	p("\nWriting %s...", realPath)
	tmpPath := realPath + ".patching"
	if err := os.WriteFile(tmpPath, buf, 0755); err != nil {
		return out.String(), fmt.Errorf("failed to write patched binary to %s: %w", tmpPath, err)
	}

	signLog, err := SignMachOFile(info.Format, tmpPath)
	out.WriteString(signLog)
	if err != nil {
		_ = os.Remove(tmpPath)
		return out.String(), err
	}

	if err := SwapExecutable(tmpPath, realPath); err != nil {
		return out.String(), err
	}
	p("Done ✓")

	return out.String(), nil
}
