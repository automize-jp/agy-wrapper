package env

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// BuildLaunchCommand constructs the exec.Cmd for proxying agy execution.
func BuildLaunchCommand(res BinaryResolution, selfDir string, args []string) *exec.Cmd {
	if !res.ViaScript {
		return exec.Command(res.RealBin, args...)
	}

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		ext := strings.ToLower(filepath.Ext(res.LaunchTarget))
		switch ext {
		case ".cmd", ".bat":
			cmdArgs := append([]string{"/c", res.LaunchTarget}, args...)
			cmd = exec.Command("cmd.exe", cmdArgs...)
		case ".ps1":
			cmdArgs := append([]string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", res.LaunchTarget}, args...)
			cmd = exec.Command("powershell", cmdArgs...)
		default:
			cmd = exec.Command(res.LaunchTarget, args...)
		}
	} else {
		cmd = exec.Command(res.LaunchTarget, args...)
	}

	cmd.Env = filterDirFromPathEnv(os.Environ(), selfDir)
	return cmd
}

func filterDirFromPathEnv(environ []string, excludeDir string) []string {
	absExclude, err := filepath.Abs(excludeDir)
	if err != nil {
		absExclude = excludeDir
	}

	out := make([]string, 0, len(environ))
	for _, entry := range environ {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || !isPathEnvKey(k) {
			out = append(out, entry)
			continue
		}

		var kept []string
		for _, dir := range filepath.SplitList(v) {
			if dir == "" {
				continue
			}
			absDir, err := filepath.Abs(dir)
			if err != nil {
				absDir = dir
			}
			if samePath(absDir, absExclude) {
				continue
			}
			kept = append(kept, dir)
		}
		out = append(out, k+"="+strings.Join(kept, string(os.PathListSeparator)))
	}
	return out
}

func isPathEnvKey(k string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(k, "PATH")
	}
	return k == "PATH"
}
