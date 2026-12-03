package env

import (
	"path/filepath"
	"strings"
)

func splitStatements(line string) []string {
	var stmts []string
	var cur strings.Builder
	var quote byte

	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			cur.WriteByte(c)
			if c == '\\' && quote == '"' && i+1 < len(line) {
				i++
				cur.WriteByte(line[i])
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			cur.WriteByte(c)
			continue
		}
		if c == ';' {
			stmts = append(stmts, cur.String())
			cur.Reset()
			continue
		}
		if (c == '&' || c == '|') && i+1 < len(line) && line[i+1] == c {
			stmts = append(stmts, cur.String())
			cur.Reset()
			i++
			continue
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		stmts = append(stmts, cur.String())
	}
	return stmts
}

func tokenizeCommand(stmt string) []string {
	var tokens []string
	var cur strings.Builder
	var quote byte
	inTok := false

	for i := 0; i < len(stmt); i++ {
		c := stmt[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			} else if c == '\\' && quote == '"' && i+1 < len(stmt) && (stmt[i+1] == '"' || stmt[i+1] == '\\') {
				i++
				cur.WriteByte(stmt[i])
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			inTok = true
			continue
		}
		if c == ' ' || c == '\t' {
			if inTok {
				tokens = append(tokens, cur.String())
				cur.Reset()
				inTok = false
			}
			continue
		}
		cur.WriteByte(c)
		inTok = true
	}
	if inTok {
		tokens = append(tokens, cur.String())
	}
	return tokens
}

func expandDirMacros(val, baseDir, scriptPath string) string {
	dirSub := baseDir
	batchDirSub := baseDir + string(filepath.Separator)

	replacements := []string{
		`$(cd "$(dirname "$0")" && pwd)`, dirSub,
		`$(cd '$(dirname "$0")' && pwd)`, dirSub,
		`$(dirname "$0")`, dirSub,
		`$(dirname $0)`, dirSub,
		"`dirname \"$0\"`", dirSub,
		"`dirname $0`", dirSub,
		"${0%/*}", dirSub,
		"$PSScriptRoot", dirSub,
		"${PSScriptRoot}", dirSub,
		"%~dp0", batchDirSub,
		"%~DP0", batchDirSub,
		"${0}", scriptPath,
		"$0", scriptPath,
	}
	return strings.NewReplacer(replacements...).Replace(val)
}

func expandUserVars(val string, vars map[string]string, flavor string) string {
	out := val
	for k, v := range vars {
		if flavor == "batch" {
			out = replaceCaseInsensitive(out, "%"+k+"%", v)
		} else {
			out = strings.ReplaceAll(out, "${"+k+"}", v)
			out = strings.ReplaceAll(out, "$"+k, v)
		}
	}
	return out
}

func replaceCaseInsensitive(s, oldSub, newSub string) string {
	lowerS := strings.ToLower(s)
	lowerOld := strings.ToLower(oldSub)
	idx := strings.Index(lowerS, lowerOld)
	if idx < 0 {
		return s
	}
	var b strings.Builder
	pos := 0
	for idx >= 0 {
		b.WriteString(s[pos : pos+idx])
		b.WriteString(newSub)
		pos += idx + len(oldSub)
		idx = strings.Index(lowerS[pos:], lowerOld)
	}
	b.WriteString(s[pos:])
	return b.String()
}

func normalizeCandidate(raw, baseDir string) (string, bool) {
	cleaned := strings.TrimSpace(unquoteToken(raw))
	if cleaned == "" || strings.HasPrefix(cleaned, "-") {
		return "", false
	}
	if strings.Contains(cleaned, "$") || strings.Contains(cleaned, "%") {
		return "", false
	}
	if !allowedExecNames[strings.ToLower(baseNameWithoutExt(cleaned))] {
		return "", false
	}
	if !isAbsAnyOS(cleaned) {
		cleaned = filepath.Join(baseDir, cleaned)
	}
	return filepath.Clean(cleaned), true
}

func isAbsAnyOS(p string) bool {
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return true
	}
	return len(p) >= 3 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

func baseNameWithoutExt(p string) string {
	idx := strings.LastIndexAny(p, `/\`)
	base := p
	if idx >= 0 {
		base = p[idx+1:]
	}
	if dot := strings.LastIndexByte(base, '.'); dot > 0 {
		return base[:dot]
	}
	return base
}

func unquoteToken(s string) string {
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

func isInlineEnvAssign(tok string) bool {
	k, _, ok := strings.Cut(tok, "=")
	return ok && isIdent(k)
}

func isIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
		if !isAlphaNum || (i == 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func uniqueNonEmpty(items []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, item := range items {
		if item != "" && !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	return out
}
