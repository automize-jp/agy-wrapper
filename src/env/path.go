package env

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func IsDirInPath(targetDir string) bool {
	cleanTarget, err := filepath.Abs(targetDir)
	if err != nil {
		cleanTarget = targetDir
	}

	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		absDir, err := filepath.Abs(dir)
		if err != nil {
			absDir = dir
		}
		if samePath(absDir, cleanTarget) {
			return true
		}
	}

	if runtime.GOOS == "windows" {
		out, err := exec.Command("reg", "query", "HKCU\\Environment", "/v", "Path").Output()
		if err == nil {
			str := string(out)
			var pathVal string
			if idx := strings.Index(str, "REG_SZ"); idx != -1 {
				pathVal = strings.TrimSpace(str[idx+len("REG_SZ"):])
			} else if idx := strings.Index(str, "REG_EXPAND_SZ"); idx != -1 {
				pathVal = strings.TrimSpace(str[idx+len("REG_EXPAND_SZ"):])
			}
			if pathVal != "" {
				for _, part := range strings.Split(pathVal, ";") {
					part = strings.TrimSpace(part)
					if strings.EqualFold(filepath.Clean(part), cleanTarget) {
						return true
					}
				}
			}
		}
	}

	return false
}

func AddToUserPath(targetDir string) error {
	absDir, err := filepath.Abs(targetDir)
	if err != nil {
		absDir = targetDir
	}

	if runtime.GOOS == "windows" {
		psCmd := fmt.Sprintf(`$p = [Environment]::GetEnvironmentVariable("Path", "User"); $parts = $p -split ';' | Where-Object { $_ -ne '' -and $_ -ne '%s' }; [Environment]::SetEnvironmentVariable("Path", "%s;" + ($parts -join ';'), "User")`, absDir, absDir)
		cmd := exec.Command("powershell", "-NoProfile", "-Command", psCmd)
		return cmd.Run()
	}

	home, _ := os.UserHomeDir()
	shellConfig := filepath.Join(home, ".bashrc")
	if _, err := os.Stat(filepath.Join(home, ".zshrc")); err == nil {
		shellConfig = filepath.Join(home, ".zshrc")
	}

	f, err := os.OpenFile(shellConfig, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer f.Close()

	line := fmt.Sprintf("\nexport PATH=\"%s:$PATH\"\n", absDir)
	_, err = f.WriteString(line)
	return err
}
