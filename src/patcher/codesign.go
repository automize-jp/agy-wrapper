package patcher

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// signMachOFile applies an ad-hoc signature and verifies it on macOS before binary swap.
func signMachOFile(format, filePath string) (string, error) {
	if format != "macho" && format != "macho32" {
		return "", nil
	}
	if runtime.GOOS != "darwin" {
		return "  Skipping codesign (non-macOS host)\n", nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	signCmd := exec.CommandContext(ctx, "codesign", "--force", "--sign", "-", filePath)
	if out, err := signCmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("codesign failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}

	verifyCmd := exec.CommandContext(ctx, "codesign", "--verify", "--strict", filePath)
	if out, err := verifyCmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("codesign verification failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}

	return "  Signed (ad-hoc) and verified via codesign ✓\n", nil
}
