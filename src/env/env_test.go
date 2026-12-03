package env

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func mockMachOBytes(extra ...byte) []byte {
	buf := make([]byte, 128)
	copy(buf[:4], []byte("\xcf\xfa\xed\xfe"))
	buf = append(buf, extra...)
	return buf
}

func mockPEBytes(peOff uint32) []byte {
	size := int(peOff) + 8
	if size < 0x48 {
		size = 0x48
	}
	buf := make([]byte, size)
	copy(buf[:2], []byte("MZ"))
	binary.LittleEndian.PutUint32(buf[0x3C:0x40], peOff)
	copy(buf[peOff:peOff+4], []byte("PE\x00\x00"))
	return buf
}

func writeExecutable(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, data, 0755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func evalTempDir(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(tmp); err == nil {
		return resolved
	}
	return tmp
}

func TestResolveBinary_HomebrewBashWrapper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink/shebang test")
	}

	tmp := evalTempDir(t)
	selfDir := filepath.Join(tmp, "self")
	binDir := filepath.Join(tmp, "usr-local-bin")
	caskDir := filepath.Join(tmp, "Caskroom", "antigravity-cli", "1.5.22")

	realBin := filepath.Join(caskDir, "antigravity")
	writeExecutable(t, realBin, mockMachOBytes())

	hbScript := filepath.Join(caskDir, ".homebrew-command-wrappers", "agy")
	scriptBody := "#!/bin/bash\nAGY_CLI_DISABLE_AUTO_UPDATE=\"true\" exec \"" + realBin + "\"  \"$@\"\n"
	writeExecutable(t, hbScript, []byte(scriptBody))

	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	symlinkBin := filepath.Join(binDir, "agy")
	if err := os.Symlink(hbScript, symlinkBin); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", selfDir+string(os.PathListSeparator)+binDir)

	res, err := ResolveBinary(filepath.Join(selfDir, "agy"), selfDir)
	if err != nil {
		t.Fatalf("ResolveBinary failed: %v", err)
	}
	if res.RealBin != realBin {
		t.Fatalf("RealBin = %q, want %q", res.RealBin, realBin)
	}
	if res.LaunchTarget != symlinkBin {
		t.Fatalf("LaunchTarget = %q, want %q", res.LaunchTarget, symlinkBin)
	}
	if !res.ViaScript {
		t.Fatalf("expected ViaScript = true")
	}
}

func TestResolveBinary_RelativeDirnameAndVars(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shebang test")
	}

	tmp := evalTempDir(t)
	binDir := filepath.Join(tmp, "bin")
	realBin := filepath.Join(binDir, "antigravity-cli")
	writeExecutable(t, realBin, mockMachOBytes())

	wrapperScript := filepath.Join(binDir, "agy")
	scriptBody := "#!/bin/sh\nAPP_DIR=\"$(dirname \"$0\")\"\nTARGET=\"$APP_DIR/antigravity-cli\"\nexec \"$TARGET\" \"$@\"\n"
	writeExecutable(t, wrapperScript, []byte(scriptBody))

	t.Setenv("PATH", binDir)
	res, err := ResolveBinary("/nonexistent/self/agy", "/nonexistent/self")
	if err != nil {
		t.Fatalf("ResolveBinary failed: %v", err)
	}
	if res.RealBin != realBin || !res.ViaScript || res.LaunchTarget != wrapperScript {
		t.Fatalf("unexpected resolution: %+v", res)
	}
}

func TestResolveBinary_SkipsWrapperMarkersAndNonNative(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable bit test")
	}

	tmp := evalTempDir(t)
	dir1 := filepath.Join(tmp, "dir1")
	dir2 := filepath.Join(tmp, "dir2")
	dir3 := filepath.Join(tmp, "dir3")
	dir4 := filepath.Join(tmp, "dir4")

	// dir1: binary containing current WrapperMarker -> must skip
	writeExecutable(t, filepath.Join(dir1, "agy"), mockMachOBytes([]byte(WrapperMarker)...))
	// dir2: binary containing legacy agy-wrapper module path -> must skip
	writeExecutable(t, filepath.Join(dir2, "agy"), mockMachOBytes([]byte("agy-wrapper/src/env")...))
	// dir3: plain text non-script file -> must skip
	writeExecutable(t, filepath.Join(dir3, "agy"), []byte("not a valid binary or script"))
	// dir4: small valid Mach-O binary without wrapper markers -> must select
	expectedReal := filepath.Join(dir4, "agy")
	writeExecutable(t, expectedReal, mockMachOBytes())

	t.Setenv("PATH", strings.Join([]string{dir1, dir2, dir3, dir4}, string(os.PathListSeparator)))

	res, err := ResolveBinary("/nonexistent/self/agy", "/nonexistent/self")
	if err != nil {
		t.Fatalf("ResolveBinary failed: %v", err)
	}
	if res.RealBin != expectedReal || res.ViaScript {
		t.Fatalf("got %+v, want RealBin=%q ViaScript=false", res, expectedReal)
	}
}

func TestResolveBinary_CycleProtection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shebang test")
	}

	tmp := evalTempDir(t)
	binDir := filepath.Join(tmp, "bin")
	scriptA := filepath.Join(binDir, "agy")
	scriptB := filepath.Join(binDir, "antigravity")

	writeExecutable(t, scriptA, []byte("#!/bin/sh\nexec \""+scriptB+"\" \"$@\"\n"))
	writeExecutable(t, scriptB, []byte("#!/bin/sh\nexec \""+scriptA+"\" \"$@\"\n"))

	t.Setenv("PATH", binDir)
	if _, err := ResolveBinary("/nonexistent/self/agy", "/nonexistent/self"); err == nil {
		t.Fatalf("expected error on cyclic wrapper scripts, got nil")
	}
}

func TestExtractScriptCandidates_PrioritizesAntigravityCliAndWindowsFormats(t *testing.T) {
	tmp := t.TempDir()

	cmdScript := filepath.Join(tmp, "agy.cmd")
	cmdContent := "@echo off\r\nREM ignore other tool\r\n\"%~dp0\\helper.exe\" %*\r\n\"%~dp0\\antigravity.exe\" %*\r\n\"C:\\opt\\antigravity-cli\\agy.exe\" %*\r\n"
	if err := os.WriteFile(cmdScript, []byte(cmdContent), 0644); err != nil {
		t.Fatal(err)
	}

	gotCmd, err := extractScriptCandidates(cmdScript, cmdScript)
	if err != nil {
		t.Fatalf("extractScriptCandidates(.cmd) failed: %v", err)
	}
	if len(gotCmd) != 2 {
		t.Fatalf("expected 2 allowed candidates, got %v", gotCmd)
	}
	if !strings.Contains(strings.ToLower(gotCmd[0]), "antigravity-cli") {
		t.Fatalf("expected antigravity-cli path first, got %v", gotCmd)
	}

	ps1Script := filepath.Join(tmp, "agy.ps1")
	ps1Content := "& \"$PSScriptRoot" + string(os.PathSeparator) + "antigravity-cli.exe\" @args\n"
	if err := os.WriteFile(ps1Script, []byte(ps1Content), 0644); err != nil {
		t.Fatal(err)
	}
	gotPS1, err := extractScriptCandidates(ps1Script, ps1Script)
	if err != nil {
		t.Fatalf("extractScriptCandidates(.ps1) failed: %v", err)
	}
	wantPS1 := filepath.Join(tmp, "antigravity-cli.exe")
	if len(gotPS1) != 1 || gotPS1[0] != wantPS1 {
		t.Fatalf("got %v, want [%s]", gotPS1, wantPS1)
	}
}

func TestIsCandidateWrapper_PEHeaderBeyond4KB(t *testing.T) {
	tmp := t.TempDir()
	pePath := filepath.Join(tmp, "antigravity.exe")
	writeExecutable(t, pePath, mockPEBytes(5000))

	if IsCandidateWrapper(pePath) {
		t.Fatalf("expected PE binary with e_lfanew=5000 to be accepted as native binary")
	}
}

func TestBuildLaunchCommand_StripsSelfDirFromPath(t *testing.T) {
	selfDir := filepath.Join(t.TempDir(), "self")
	otherDir := filepath.Join(t.TempDir(), "other")
	t.Setenv("PATH", selfDir+string(os.PathListSeparator)+otherDir)

	res := BinaryResolution{
		RealBin:      filepath.Join(otherDir, "antigravity"),
		LaunchTarget: filepath.Join(otherDir, "agy"),
		ViaScript:    true,
	}
	cmd := BuildLaunchCommand(res, selfDir, []string{"--version"})

	var gotPath string
	for _, entry := range cmd.Env {
		if strings.HasPrefix(entry, "PATH=") {
			gotPath = strings.TrimPrefix(entry, "PATH=")
			break
		}
	}
	if strings.Contains(gotPath, selfDir) {
		t.Fatalf("expected selfDir %q stripped from PATH, got %q", selfDir, gotPath)
	}
	if !strings.Contains(gotPath, otherDir) {
		t.Fatalf("expected otherDir %q preserved in PATH, got %q", otherDir, gotPath)
	}
}
