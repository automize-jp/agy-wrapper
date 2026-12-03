package env

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const maxResolveDepth = 5

// BinaryResolution describes both the resolved native binary and how agy should be launched.
type BinaryResolution struct {
	RealBin      string
	LaunchTarget string
	ViaScript    bool
}

// FindRealBinary locates the upstream native 'agy' binary in PATH.
func FindRealBinary(selfExe, selfDir string) (string, error) {
	res, err := ResolveBinary(selfExe, selfDir)
	if err != nil {
		return "", err
	}
	return res.RealBin, nil
}

// ResolveBinary locates the upstream native binary and the launch entrypoint in PATH.
func ResolveBinary(selfExe, selfDir string) (BinaryResolution, error) {
	dirs := filepath.SplitList(os.Getenv("PATH"))
	extensions := candidateExtensions()

	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		absDir, err := filepath.Abs(dir)
		if err != nil {
			absDir = dir
		}
		if samePath(absDir, selfDir) {
			continue
		}

		for _, ext := range extensions {
			candidate := filepath.Join(absDir, "agy"+ext)
			visited := make(map[string]bool)
			realBin, viaScript, ok := resolveCandidatePath(candidate, selfExe, 0, visited, false)
			if !ok {
				continue
			}
			launchTarget := realBin
			if viaScript {
				launchTarget = candidate
			}
			return BinaryResolution{
				RealBin:      realBin,
				LaunchTarget: launchTarget,
				ViaScript:    viaScript,
			}, nil
		}
	}

	return BinaryResolution{}, fmt.Errorf("original 'agy' binary not found in PATH")
}

func resolveCandidatePath(targetPath, selfExe string, depth int, visited map[string]bool, viaScript bool) (string, bool, bool) {
	if depth > maxResolveDepth {
		return "", false, false
	}

	evalCandidate, err := filepath.EvalSymlinks(targetPath)
	if err != nil {
		return "", false, false
	}
	if samePath(evalCandidate, selfExe) || visited[evalCandidate] {
		return "", false, false
	}
	visited[evalCandidate] = true

	fi, err := os.Stat(evalCandidate)
	if err != nil || fi.IsDir() {
		return "", false, false
	}
	if runtime.GOOS != "windows" && fi.Mode()&0111 == 0 {
		return "", false, false
	}

	if isNativeBinaryFile(evalCandidate, fi.Size()) {
		return evalCandidate, viaScript, true
	}

	if isWrapperScript(evalCandidate, fi.Size()) {
		subCandidates, err := extractScriptCandidates(evalCandidate, targetPath)
		if err != nil {
			return "", false, false
		}
		for _, sub := range subCandidates {
			if realBin, subViaScript, ok := resolveCandidatePath(sub, selfExe, depth+1, visited, true); ok {
				return realBin, subViaScript, true
			}
		}
	}

	return "", false, false
}

func candidateExtensions() []string {
	if runtime.GOOS != "windows" {
		return []string{""}
	}
	pathext := os.Getenv("PATHEXT")
	if pathext == "" {
		pathext = ".COM;.EXE;.BAT;.CMD;.PS1"
	}
	var extensions []string
	hasPS1 := false
	for _, ext := range strings.Split(pathext, ";") {
		if ext == "" {
			continue
		}
		lower := strings.ToLower(ext)
		if lower == ".ps1" {
			hasPS1 = true
		}
		extensions = append(extensions, lower)
	}
	if !hasPS1 {
		extensions = append(extensions, ".ps1")
	}
	return extensions
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}
