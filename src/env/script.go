package env

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const maxScriptSize = 1024 * 1024 // 1 MB

var allowedExecNames = map[string]bool{
	"agy":             true,
	"antigravity":     true,
	"antigravity-cli": true,
}

func isWrapperScript(candidatePath string, size int64) bool {
	if size <= 0 || size > maxScriptSize {
		return false
	}
	ext := strings.ToLower(filepath.Ext(candidatePath))
	if ext == ".sh" || ext == ".cmd" || ext == ".bat" || ext == ".ps1" {
		return true
	}
	f, err := os.Open(candidatePath)
	if err != nil {
		return false
	}
	defer f.Close()

	var magic [2]byte
	n, err := f.Read(magic[:])
	return err == nil && n == 2 && magic[0] == '#' && magic[1] == '!'
}

func extractScriptCandidates(scriptPath, originalPath string) ([]string, error) {
	data, err := os.ReadFile(scriptPath)
	if err != nil {
		return nil, err
	}
	content := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(content, "\n")

	ext := strings.ToLower(filepath.Ext(scriptPath))
	flavor := "posix"
	if ext == ".cmd" || ext == ".bat" {
		flavor = "batch"
	} else if ext == ".ps1" {
		flavor = "ps1"
	}

	baseDirs := uniqueNonEmpty([]string{
		filepath.Dir(scriptPath),
		filepath.Dir(originalPath),
	})

	var candidates []string
	seen := make(map[string]bool)
	for _, baseDir := range baseDirs {
		for _, path := range scanScriptLines(lines, flavor, baseDir, scriptPath) {
			if !seen[path] {
				seen[path] = true
				candidates = append(candidates, path)
			}
		}
	}

	// Prioritize candidates whose path contains "antigravity-cli".
	sort.SliceStable(candidates, func(i, j int) bool {
		iPref := strings.Contains(strings.ToLower(candidates[i]), "antigravity-cli")
		jPref := strings.Contains(strings.ToLower(candidates[j]), "antigravity-cli")
		return iPref && !jPref
	})
	return candidates, nil
}

func scanScriptLines(lines []string, flavor, baseDir, scriptPath string) []string {
	vars := make(map[string]string)
	var out []string

	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if isCommentOrEmpty(line, flavor) {
			continue
		}
		line = expandDirMacros(line, baseDir, scriptPath)
		if key, val, ok := parseVarAssignment(line, flavor); ok {
			vars[key] = expandUserVars(val, vars, flavor)
			continue
		}
		for _, stmt := range splitStatements(line) {
			tokens := tokenizeCommand(stmt)
			if cmd := extractCommandToken(tokens, flavor); cmd != "" {
				expanded := expandUserVars(cmd, vars, flavor)
				if resolved, ok := normalizeCandidate(expanded, baseDir); ok {
					out = append(out, resolved)
				}
			}
		}
	}
	return out
}

func isCommentOrEmpty(line, flavor string) bool {
	if line == "" {
		return true
	}
	if flavor == "batch" {
		lower := strings.ToLower(line)
		return strings.HasPrefix(lower, "rem ") || lower == "rem" ||
			strings.HasPrefix(line, "::") || strings.EqualFold(line, "@echo off") ||
			strings.EqualFold(line, "echo off")
	}
	return strings.HasPrefix(line, "#")
}

func parseVarAssignment(line, flavor string) (string, string, bool) {
	if flavor == "batch" {
		rest := strings.TrimPrefix(line, "@")
		if len(rest) >= 4 && strings.EqualFold(rest[:4], "set ") {
			expr := strings.TrimSpace(rest[4:])
			expr = strings.Trim(expr, `"`)
			if k, v, ok := strings.Cut(expr, "="); ok && isIdent(k) {
				return strings.ToUpper(k), unquoteToken(v), true
			}
		}
		return "", "", false
	}
	if flavor == "ps1" {
		if strings.HasPrefix(line, "$") {
			if k, v, ok := strings.Cut(line[1:], "="); ok {
				k = strings.TrimSpace(k)
				if isIdent(k) {
					return k, unquoteToken(strings.TrimSpace(v)), true
				}
			}
		}
		return "", "", false
	}
	tokens := tokenizeCommand(line)
	if len(tokens) == 1 && isInlineEnvAssign(tokens[0]) {
		k, v, _ := strings.Cut(tokens[0], "=")
		return k, v, true
	}
	if len(tokens) == 2 && tokens[0] == "export" && isInlineEnvAssign(tokens[1]) {
		k, v, _ := strings.Cut(tokens[1], "=")
		return k, v, true
	}
	return "", "", false
}

func extractCommandToken(tokens []string, flavor string) string {
	if len(tokens) == 0 {
		return ""
	}
	i := 0
	if flavor == "batch" {
		tokens[0] = strings.TrimPrefix(tokens[0], "@")
		if strings.EqualFold(tokens[0], "call") {
			i++
		} else if strings.EqualFold(tokens[0], "start") {
			i++
			for i < len(tokens) && (strings.HasPrefix(tokens[i], "/") || tokens[i] == `""`) {
				i++
			}
		}
		if i < len(tokens) {
			return tokens[i]
		}
		return ""
	}
	if flavor == "ps1" {
		if tokens[0] == "&" || tokens[0] == "." {
			i++
		}
		if i < len(tokens) {
			return tokens[i]
		}
		return ""
	}
	// POSIX: skip leading inline VAR=VAL assignments and `exec` flags.
	for i < len(tokens) && isInlineEnvAssign(tokens[i]) {
		i++
	}
	if i < len(tokens) && tokens[i] == "exec" {
		i++
		for i < len(tokens) && strings.HasPrefix(tokens[i], "-") {
			if tokens[i] == "-a" {
				i++
			}
			i++
		}
	}
	if i < len(tokens) {
		return tokens[i]
	}
	return ""
}
