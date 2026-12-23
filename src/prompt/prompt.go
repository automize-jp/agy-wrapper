package prompt

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"agy-wrapper/src/parser"
)

//go:embed prompts/*/*
var embeddedPrompts embed.FS

type PromptToolInfo struct {
	Name     string
	OpenTag  string
	CloseTag string
}

var ExtractableTools = []PromptToolInfo{
	{Name: "grill-me", OpenTag: "<GRILL_ME>", CloseTag: "</GRILL_ME>"},
	{Name: "plan", OpenTag: "<PLAN>", CloseTag: "</PLAN>"},
	{Name: "learn", OpenTag: "<LEARN>", CloseTag: "</LEARN>"},
}

// PromptVariant describes a versioned (e.g. "v2") or unversioned ("") prompt file.
type PromptVariant struct {
	Tool       string
	Version    string
	Number     int
	HasVersion bool
	Data       []byte
}

func promptSearchDirs(platform string) []string {
	candidates := []string{
		filepath.Join("prompts", platform),
		filepath.Join("src", "prompt", "prompts", platform),
	}
	if selfExe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(selfExe), "prompts", platform))
	}
	return candidates
}

// LoadPromptFile reads a prompt file from disk or falls back to embedded assets
func LoadPromptFile(platform, toolName, suffix string) ([]byte, error) {
	fileName := toolName + suffix + ".md"

	// 1. Try disk paths: ./prompts/<platform>/, ./src/prompt/prompts/<platform>/, <exeDir>/prompts/<platform>/
	for _, dir := range promptSearchDirs(platform) {
		if data, err := os.ReadFile(filepath.Join(dir, fileName)); err == nil {
			return bytes.TrimRight(data, "\r\n"), nil
		}
	}

	// 2. Fallback to embedded prompts
	embedPath := fmt.Sprintf("prompts/%s/%s", platform, fileName)
	if data, err := fs.ReadFile(embeddedPrompts, embedPath); err == nil {
		return bytes.TrimRight(data, "\r\n"), nil
	}

	return nil, fmt.Errorf("prompt file not found: %s", fileName)
}

func parsePromptFileVersion(fileName, toolName string, isFixed bool) (version string, num int, hasVersion bool, ok bool) {
	ext := ".md"
	if isFixed {
		ext = ".fixed.md"
	}
	if fileName == toolName+ext {
		return "", 0, false, true
	}
	prefix := toolName + ".v"
	if !strings.HasPrefix(fileName, prefix) || !strings.HasSuffix(fileName, ext) {
		return "", 0, false, false
	}
	digits := fileName[len(prefix) : len(fileName)-len(ext)]
	if len(digits) == 0 {
		return "", 0, false, false
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return "", 0, false, false
		}
	}
	n, err := strconv.Atoi(digits)
	if err != nil {
		return "", 0, false, false
	}
	return "v" + digits, n, true, true
}

func discoverPromptVariants(platform, toolName string, isFixed bool) ([]PromptVariant, error) {
	type versionMeta struct {
		version    string
		number     int
		hasVersion bool
	}
	seen := make(map[string]versionMeta)
	record := func(fileName string) {
		ver, num, hasVer, ok := parsePromptFileVersion(fileName, toolName, isFixed)
		if !ok {
			return
		}
		seen[ver] = versionMeta{version: ver, number: num, hasVersion: hasVer}
	}

	embedDir := fmt.Sprintf("prompts/%s", platform)
	if entries, err := fs.ReadDir(embeddedPrompts, embedDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				record(e.Name())
			}
		}
	}
	for _, dir := range promptSearchDirs(platform) {
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				if !e.IsDir() {
					record(e.Name())
				}
			}
		}
	}

	var variants []PromptVariant
	for _, vm := range seen {
		suffix := ""
		if vm.hasVersion {
			suffix = "." + vm.version
		}
		if isFixed {
			suffix += ".fixed"
		}
		data, err := LoadPromptFile(platform, toolName, suffix)
		if err != nil {
			continue
		}
		variants = append(variants, PromptVariant{
			Tool:       toolName,
			Version:    vm.version,
			Number:     vm.number,
			HasVersion: vm.hasVersion,
			Data:       data,
		})
	}

	if len(variants) == 0 {
		ext := ".md"
		if isFixed {
			ext = ".fixed.md"
		}
		return nil, fmt.Errorf("prompt file not found: %s%s", toolName, ext)
	}

	// Sort descending by version: highest v{N} first, unversioned ("") last.
	sort.Slice(variants, func(i, j int) bool {
		if variants[i].HasVersion != variants[j].HasVersion {
			return variants[i].HasVersion
		}
		if variants[i].Number != variants[j].Number {
			return variants[i].Number > variants[j].Number
		}
		return variants[i].Version > variants[j].Version
	})
	return variants, nil
}

// LoadPromptVersions returns all upstream prompt variants (<tool>.v{N}.md and <tool>.md)
// ordered from highest version down to unversioned ("").
func LoadPromptVersions(platform, toolName string) ([]PromptVariant, error) {
	return discoverPromptVariants(platform, toolName, false)
}

// LoadFixedPromptVersions returns all fixed prompt variants (<tool>.v{N}.fixed.md and <tool>.fixed.md)
// ordered from highest version down to unversioned ("").
func LoadFixedPromptVersions(platform, toolName string) ([]PromptVariant, error) {
	return discoverPromptVariants(platform, toolName, true)
}

// LoadFixedPromptForVersion loads <tool>.<version>.fixed.md when version is non-empty,
// falling back to unversioned <tool>.fixed.md if the versioned fixed file does not exist.
func LoadFixedPromptForVersion(platform, toolName, version string) ([]byte, error) {
	if version != "" {
		if data, err := LoadPromptFile(platform, toolName, "."+version+".fixed"); err == nil {
			return data, nil
		}
	}
	return LoadPromptFile(platform, toolName, ".fixed")
}

// ExtractPrompts scans the binary and exports matching prompt XML tags to disk or stdout
func ExtractPrompts(binaryPath string, outDir string, toStdout bool, filterTool string) (string, error) {
	var out strings.Builder
	p := func(format string, a ...any) {
		out.WriteString(fmt.Sprintf(format+"\n", a...))
	}

	realPath, err := filepath.EvalSymlinks(binaryPath)
	if err != nil {
		realPath = binaryPath
	}

	data, err := os.ReadFile(realPath)
	if err != nil {
		return out.String(), fmt.Errorf("failed to read binary from %s: %w", realPath, err)
	}

	info, err := parser.ParseBinary(data)
	if err != nil {
		return out.String(), fmt.Errorf("failed to parse binary: %w", err)
	}

	platform := info.Platform()
	if outDir == "" {
		outDir = filepath.Join("prompts", platform)
	}

	if !toStdout {
		if err := os.MkdirAll(outDir, 0755); err != nil {
			return out.String(), fmt.Errorf("failed to create output directory %s: %w", outDir, err)
		}
		p("════════════════════════════════════════════════════════════")
		p("Binary: %s", realPath)
		p("Platform: %s", platform)
		if filterTool != "" {
			p("Filter Tool: %s", filterTool)
		}
		p("Export Directory: %s", outDir)
		p("════════════════════════════════════════════════════════════")
	}

	// Check if backup original binary exists
	originalPath := realPath + ".original"
	origData, _ := os.ReadFile(originalPath)

	extractedCount := 0
	for _, tool := range ExtractableTools {
		if filterTool != "" && !strings.EqualFold(tool.Name, filterTool) {
			continue
		}
		openTag := []byte(tool.OpenTag)
		closeTag := []byte(tool.CloseTag)

		s := bytes.Index(data, openTag)
		if s < 0 {
			if !toStdout {
				p("[-] %s (%s): Tag not found in binary", tool.Name, tool.OpenTag)
			}
			continue
		}

		e := bytes.Index(data[s:], closeTag)
		if e < 0 {
			if !toStdout {
				p("[-] %s (%s): Closing tag %s not found", tool.Name, tool.OpenTag, tool.CloseTag)
			}
			continue
		}

		end := s + e + len(closeTag)
		block := data[s:end]
		h := sha256.Sum256(block)
		sha := hex.EncodeToString(h[:])

		if toStdout {
			fmt.Println(string(block))
		} else {
			filePath := filepath.Join(outDir, tool.Name+".md")
			if err := os.WriteFile(filePath, block, 0644); err != nil {
				p("[!] %s: Failed to write %s: %v", tool.Name, filePath, err)
				continue
			}

			p("[✓] %s (Tag: %s)", tool.Name, tool.OpenTag)
			p("    Offset: 0x%x, Size: %d bytes", s, len(block))
			p("    SHA256: %s", sha)
			p("    Saved to: %s", filePath)

			if len(origData) > 0 {
				origS := bytes.Index(origData, openTag)
				if origS >= 0 {
					origE := bytes.Index(origData[origS:], closeTag)
					if origE >= 0 {
						origBlock := origData[origS : origS+origE+len(closeTag)]
						if !bytes.Equal(origBlock, block) {
							origFilePath := filepath.Join(outDir, tool.Name+".original.md")
							_ = os.WriteFile(origFilePath, origBlock, 0644)
							origH := sha256.Sum256(origBlock)
							p("    Backup upstream extracted: %s (Size: %d bytes, SHA256: %s)", origFilePath, len(origBlock), hex.EncodeToString(origH[:]))
						}
					}
				}
			}
			p("")
		}
		extractedCount++
	}

	if !toStdout {
		p("Exported %d prompt(s) successfully.", extractedCount)
		p("════════════════════════════════════════════════════════════")
	}

	return out.String(), nil
}
