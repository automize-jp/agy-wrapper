package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"agy-wrapper/src/env"
	"agy-wrapper/src/meta"
	"agy-wrapper/src/patcher"
	"agy-wrapper/src/prompt"
	"agy-wrapper/src/updater"
)

func exitCodeFromErr(err error) int {
	if exitErr, ok := err.(*exec.ExitError); ok {
		if status, ok := exitErr.Sys().(syscall.WaitStatus); ok {
			return status.ExitStatus()
		}
		return exitErr.ExitCode()
	}
	return 1
}

func reExecUpdatedWrapper(selfExe string, args []string) int {
	cmd := exec.Command(selfExe, args...)
	cmd.Env = append(os.Environ(), "AGY_WRAPPER_UPDATED=1")
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return exitCodeFromErr(err)
	}
	return 0
}

func main() {
	selfExe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	selfExe, _ = filepath.EvalSymlinks(selfExe)
	selfDir := filepath.Dir(selfExe)

	// 1. Locate original binary and launch entrypoint in PATH
	res, err := env.ResolveBinary(selfExe, selfDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	realBin := res.RealBin

	// 2. Handle --extract-prompt flag
	for i, arg := range os.Args[1:] {
		if arg == "--extract-prompt" || strings.HasPrefix(arg, "--extract-prompt=") {
			var outDir string
			var filterTool string
			toStdout := false

			if strings.HasPrefix(arg, "--extract-prompt=") {
				outDir = strings.TrimPrefix(arg, "--extract-prompt=")
			}

			for idx, a := range os.Args[1:] {
				if a == "--stdout" {
					toStdout = true
				} else if strings.HasPrefix(a, "--tool=") {
					filterTool = strings.TrimPrefix(a, "--tool=")
				} else if a == "--tool" && idx+2 < len(os.Args) {
					filterTool = os.Args[1+idx+1]
				}
			}

			if outDir == "" {
				for _, nextArg := range os.Args[1+i+1:] {
					if !strings.HasPrefix(nextArg, "-") && nextArg != filterTool {
						outDir = nextArg
						break
					}
				}
			}

			logMsg, err := prompt.ExtractPrompts(realBin, outDir, toStdout, filterTool)
			if !toStdout {
				fmt.Print(logMsg)
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "\nError: %v\n", err)
				os.Exit(1)
			}
			os.Exit(0)
		}
	}

	// 3. Ensure selfDir is in PATH on first run
	if !env.IsDirInPath(selfDir) {
		fmt.Println("===================================================================")
		fmt.Println(" [AGY Wrapper] First run detected (directory not in PATH)!")
		fmt.Printf(" Automatically adding '%s' to PATH...\n", selfDir)

		if err := env.AddToUserPath(selfDir); err != nil {
			fmt.Fprintf(os.Stderr, " Error adding to PATH: %v\n", err)
		} else {
			fmt.Println(" ✓ Successfully added to PATH!")
		}

		fmt.Printf(" Target binary: %s\n", realBin)
		if res.ViaScript {
			fmt.Printf(" Launch wrapper: %s\n", res.LaunchTarget)
		}
		fmt.Println(" Running initial dry-run verification...")
		fmt.Println("-------------------------------------------------------------------")
		logMsg, err := patcher.PatchBinary(realBin, true)
		fmt.Print(logMsg)
		fmt.Println("===================================================================")
		if err != nil {
			fmt.Fprintf(os.Stderr, " Dry-run failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Println(" [AGY Wrapper] Setup completed successfully!")
		fmt.Println(" Please restart your terminal to apply the updated PATH and use 'agy'.")
		os.Exit(0)
	}

	// 4. Handle --dry-run flag using SHA256 fast-check
	for _, arg := range os.Args[1:] {
		if arg == "--dry-run" {
			metaFile := meta.GetMetaFile()
			var m meta.PatchMeta
			metaReadOk := false
			if data, err := os.ReadFile(metaFile); err == nil {
				if err := json.Unmarshal(data, &m); err == nil {
					metaReadOk = true
				}
			}
			curSHA, _ := meta.FileSHA256(realBin)
			targetPrompts := meta.GetTargetPromptsSHA256([]string{"grill-me"})
			targetPatches := meta.GetTargetStringPatchesSHA256()
			promptsOk := metaReadOk && m.PatcherVersion == meta.CurrentPatcherVersion && meta.PromptsMatch(m.Prompts, targetPrompts) && meta.PromptsMatch(m.Patches, targetPatches)

			if metaReadOk && m.SHA256 != "" && curSHA == m.SHA256 {
				if promptsOk {
					fmt.Println("════════════════════════════════════════════════════════════")
					fmt.Printf("Binary: %s\n", realBin)
					if res.ViaScript {
						fmt.Printf("Wrapper: %s\n", res.LaunchTarget)
					}
					fmt.Printf("SHA256: %s\n", curSHA)
					fmt.Println("Prompts: target fixed prompts match record ✓")
					fmt.Println("Status: SHA256 and prompt hash match patched record ✓ (no patch needed)")
					os.Exit(0)
				}
				fmt.Println("════════════════════════════════════════════════════════════")
				fmt.Printf("Binary: %s\n", realBin)
				if res.ViaScript {
					fmt.Printf("Wrapper: %s\n", res.LaunchTarget)
				}
				fmt.Printf("SHA256: %s (patched with previous prompt version)\n", curSHA)
				fmt.Println("Status: Prompt .fixed changed (old patch detected). Simulating dry-run re-patch...")
				logMsg, err := patcher.PatchBinary(realBin, true)
				fmt.Print(logMsg)
				if err != nil {
					fmt.Fprintf(os.Stderr, "\nError: %v\n", err)
					os.Exit(1)
				}
				os.Exit(0)
			}

			fmt.Println("════════════════════════════════════════════════════════════")
			fmt.Printf("Binary: %s\n", realBin)
			if res.ViaScript {
				fmt.Printf("Wrapper: %s\n", res.LaunchTarget)
			}
			fmt.Printf("SHA256: %s (unpatched or upstream update detected)\n", curSHA)
			fmt.Println("Simulating dry-run patch...")
			logMsg, err := patcher.PatchBinary(realBin, true)
			fmt.Print(logMsg)
			if err != nil {
				fmt.Fprintf(os.Stderr, "\nError: %v\n", err)
				os.Exit(1)
			}
			os.Exit(0)
		}
	}

	// 5. On `agy update`, update agy-wrapper itself first, then re-exec with the new binary
	isUpdate := updater.IsUpdateCommand(os.Args[1:])
	if isUpdate && os.Getenv("AGY_WRAPPER_UPDATED") != "1" {
		updated, msg, err := updater.SelfUpdate(selfExe)
		if msg != "" {
			fmt.Print(msg)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "[AGY Wrapper] Warning: self-update failed: %v\n", err)
		} else if updated {
			os.Exit(reExecUpdatedWrapper(selfExe, os.Args[1:]))
		}
	}

	// 6. Normal mode: ensure binary is patched silently
	meta.EnsurePatchedSilently(realBin)

	// 7. Forward arguments, stdio streams, and exit code to target binary or wrapper script
	cmd := env.BuildLaunchCommand(res, selfDir, os.Args[1:])
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		os.Exit(exitCodeFromErr(err))
	}

	// Re-patch immediately if upstream `agy update` replaced the target binary
	if isUpdate {
		meta.EnsurePatchedSilently(realBin)
	}
}
