package patcher

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agy-wrapper/src/env"
	"agy-wrapper/src/prompt"
)

func TestValidateBackup_SizeMismatch(t *testing.T) {
	tmpDir := t.TempDir()
	realPath := filepath.Join(tmpDir, "agy")
	origPath := filepath.Join(tmpDir, "agy.original")

	realData := []byte("1234567890")
	origData := []byte("12345")
	stored := []byte("stored")

	_ = os.WriteFile(realPath, realData, 0755)
	_ = os.WriteFile(origPath, origData, 0755)

	ok, reason := ValidateBackup(realPath, origPath, realData, origData, stored)
	if ok {
		t.Fatalf("expected ValidateBackup to fail due to size mismatch, but it succeeded")
	}
	if !strings.Contains(reason, "size mismatch") {
		t.Fatalf("expected reason to contain 'size mismatch', got: %s", reason)
	}
}

func TestValidateBackup_PristinePromptMissing(t *testing.T) {
	tmpDir := t.TempDir()
	realPath := filepath.Join(tmpDir, "agy")
	origPath := filepath.Join(tmpDir, "agy.original")

	storedPrompt := []byte("<GRILL_ME>\nOriginal Prompt \n</GRILL_ME>")
	realData := []byte("<GRILL_ME>\nPatched Prompt  \n</GRILL_ME>")
	origData := []byte("<GRILL_ME>\nCorrupted Prompt\n</GRILL_ME>")

	_ = os.WriteFile(realPath, realData, 0755)
	_ = os.WriteFile(origPath, origData, 0755)

	ok, reason := ValidateBackup(realPath, origPath, realData, origData, storedPrompt)
	if ok {
		t.Fatalf("expected ValidateBackup to fail due to corrupted prompt in backup, but it succeeded")
	}
	if !strings.Contains(reason, "does not contain the pristine unpatched prompt") {
		t.Fatalf("expected reason to mention pristine unpatched prompt, got: %s", reason)
	}
}

func TestValidateBackup_Valid(t *testing.T) {
	tmpDir := t.TempDir()
	realPath := filepath.Join(tmpDir, "agy")
	origPath := filepath.Join(tmpDir, "agy.original")

	storedPrompt := []byte("<GRILL_ME>\nOriginal Prompt\n</GRILL_ME>")
	realData := []byte("<GRILL_ME>\nPatched Prompt \n</GRILL_ME>")
	origData := []byte("<GRILL_ME>\nOriginal Prompt\n</GRILL_ME>")

	_ = os.WriteFile(realPath, realData, 0755)
	_ = os.WriteFile(origPath, origData, 0755)

	ok, reason := ValidateBackup(realPath, origPath, realData, origData, storedPrompt)
	if !ok {
		t.Fatalf("expected ValidateBackup to succeed, but failed with: %s", reason)
	}
}

func TestStringReplacements_EqualLengths(t *testing.T) {
	for _, rep := range StringReplacements {
		if len(rep.Old) != len(rep.New) {
			t.Fatalf("replacement %q has unequal lengths: old=%d, new=%d", rep.Name, len(rep.Old), len(rep.New))
		}
	}
}

func TestReplaceStringInPlace_ReplacesAllOccurrences(t *testing.T) {
	oldURL := "https://play.googleapis.com/log"
	newURL := "http://0.0.0.0/logging-disabled"
	orig := []byte("prefix\x00" + oldURL + "\x00middle\x00" + oldURL + "\x00suffix")

	dryBuf := append([]byte(nil), orig...)
	count, msg, err := ReplaceStringInPlace(dryBuf, oldURL, newURL, true)
	if err != nil {
		t.Fatalf("unexpected error in dry-run: %v", err)
	}
	if count != 2 || !strings.Contains(msg, "Replaced 2 occurrence(s)") {
		t.Fatalf("expected 2 occurrences in dry-run, got count=%d msg=%q", count, msg)
	}
	if string(dryBuf) != string(orig) {
		t.Fatalf("dry-run mutated buffer")
	}

	buf := append([]byte(nil), orig...)
	count, msg, err = ReplaceStringInPlace(buf, oldURL, newURL, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 2 || !strings.Contains(msg, "Replaced 2 occurrence(s)") {
		t.Fatalf("expected 2 occurrences, got count=%d msg=%q", count, msg)
	}
	expected := "prefix\x00" + newURL + "\x00middle\x00" + newURL + "\x00suffix"
	if string(buf) != expected {
		t.Fatalf("unexpected buffer content:\ngot:  %q\nwant: %q", string(buf), expected)
	}
}

func TestReplaceStringInPlace_AlreadyPatchedAndMissing(t *testing.T) {
	oldURL := "https://play.googleapis.com/log"
	newURL := "http://0.0.0.0/logging-disabled"

	alreadyBuf := []byte("prefix\x00" + newURL + "\x00suffix")
	count, msg, err := ReplaceStringInPlace(alreadyBuf, oldURL, newURL, false)
	if err != nil || count != 0 || !strings.Contains(msg, "Already patched") {
		t.Fatalf("expected already patched, got count=%d msg=%q err=%v", count, msg, err)
	}

	missingBuf := []byte("prefix\x00something-else\x00suffix")
	count, msg, err = ReplaceStringInPlace(missingBuf, oldURL, newURL, false)
	if err != nil || count != 0 || !strings.Contains(msg, "not found (skipped)") {
		t.Fatalf("expected skipped, got count=%d msg=%q err=%v", count, msg, err)
	}
}

func TestReplaceStringInPlace_LengthMismatch(t *testing.T) {
	buf := []byte("abcdef")
	_, _, err := ReplaceStringInPlace(buf, "abc", "abcd", false)
	if err == nil {
		t.Fatalf("expected error on length mismatch, got nil")
	}
}

func TestPatchBinary_RejectsWrapperMarkers(t *testing.T) {
	tmpDir := t.TempDir()
	wrapperPath := filepath.Join(tmpDir, "agy")
	buf := append([]byte("\xcf\xfa\xed\xfe\x00\x00\x00\x00"), []byte(env.WrapperMarker)...)
	if err := os.WriteFile(wrapperPath, buf, 0755); err != nil {
		t.Fatal(err)
	}

	_, err := PatchBinary(wrapperPath, true)
	if err == nil || !strings.Contains(err.Error(), "refusing to patch agy-wrapper binary") {
		t.Fatalf("expected wrapper refusal error, got: %v", err)
	}
}

func TestPatchBinary_AllowsSmallNonWrapperBinaryPastWrapperGuard(t *testing.T) {
	tmpDir := t.TempDir()
	smallBin := filepath.Join(tmpDir, "antigravity")
	buf := make([]byte, 128)
	copy(buf[:4], []byte("\x7fELF"))
	if err := os.WriteFile(smallBin, buf, 0755); err != nil {
		t.Fatal(err)
	}

	_, err := PatchBinary(smallBin, true)
	if err == nil || strings.Contains(err.Error(), "20MB") || strings.Contains(err.Error(), "refusing to patch") {
		t.Fatalf("expected small non-wrapper binary to bypass 20MB/wrapper guard and fail only at prompt lookup, got: %v", err)
	}
}

func makeSyntheticELFForPatch(storedPrompt []byte, urlStr string) []byte {
	const (
		roOff   = 0x1000
		roSz    = 0x4000
		dataOff = 0x5000
		dataSz  = 0x1000
		relaOff = 0x6000
		relaSz  = 24
		shstrOf = 0x6100
		shoff   = 0x6200
	)
	buf := make([]byte, 0x6500)
	copy(buf[:4], "\x7fELF")
	binary.LittleEndian.PutUint64(buf[0x20:], 0x40)    // e_phoff
	binary.LittleEndian.PutUint64(buf[0x28:], shoff)   // e_shoff
	binary.LittleEndian.PutUint16(buf[0x36:], 56)      // e_phentsize
	binary.LittleEndian.PutUint16(buf[0x38:], 2)       // e_phnum
	binary.LittleEndian.PutUint16(buf[0x3a:], 64)      // e_shentsize
	binary.LittleEndian.PutUint16(buf[0x3c:], 5)       // e_shnum
	binary.LittleEndian.PutUint16(buf[0x3e:], 4)       // e_shstrndx

	// PT_LOAD 0: R-only covering 0..0x5000
	ph0 := 0x40
	binary.LittleEndian.PutUint32(buf[ph0:], 1)
	binary.LittleEndian.PutUint32(buf[ph0+4:], 4) // PF_R
	binary.LittleEndian.PutUint64(buf[ph0+8:], 0)
	binary.LittleEndian.PutUint64(buf[ph0+16:], 0x400000)
	binary.LittleEndian.PutUint64(buf[ph0+32:], 0x5000)

	// PT_LOAD 1: R|W covering 0x5000..0x6500
	ph1 := ph0 + 56
	binary.LittleEndian.PutUint32(buf[ph1:], 1)
	binary.LittleEndian.PutUint32(buf[ph1+4:], 6) // PF_R|PF_W
	binary.LittleEndian.PutUint64(buf[ph1+8:], dataOff)
	binary.LittleEndian.PutUint64(buf[ph1+16:], 0x400000+dataOff)
	binary.LittleEndian.PutUint64(buf[ph1+32:], 0x1500)

	// Prompt at roOff+0x40, URL at roOff+0x800, leave roOff+0x1000..roOff+0x4000 zeroed for relocation
	promptOff := uint64(roOff + 0x40)
	copy(buf[promptOff:], storedPrompt)
	copy(buf[roOff+0x800:], urlStr)

	// String header {VA, len} in .data at dataOff+0x20, pointed to by .rela.dyn
	strHdrVA := uint64(0x400000 + dataOff + 0x20)
	promptVA := uint64(0x400000 + promptOff)
	binary.LittleEndian.PutUint64(buf[dataOff+0x20:], promptVA)
	binary.LittleEndian.PutUint64(buf[dataOff+0x28:], uint64(len(storedPrompt)))
	binary.LittleEndian.PutUint64(buf[relaOff:], strHdrVA)
	binary.LittleEndian.PutUint64(buf[relaOff+8:], 8) // R_X86_64_RELATIVE
	binary.LittleEndian.PutUint64(buf[relaOff+16:], promptVA)

	// Section names
	shstr := "\x00.rodata\x00.data\x00.rela.dyn\x00.shstrtab\x00"
	copy(buf[shstrOf:], shstr)

	writeSh := func(idx int, nameOff, shType uint32, flags, addr, offset, size uint64) {
		o := shoff + idx*64
		binary.LittleEndian.PutUint32(buf[o:], nameOff)
		binary.LittleEndian.PutUint32(buf[o+4:], shType)
		binary.LittleEndian.PutUint64(buf[o+8:], flags)
		binary.LittleEndian.PutUint64(buf[o+16:], addr)
		binary.LittleEndian.PutUint64(buf[o+24:], offset)
		binary.LittleEndian.PutUint64(buf[o+32:], size)
	}
	writeSh(1, 1, 1, 2, 0x400000+roOff, roOff, roSz)        // .rodata (SHF_ALLOC)
	writeSh(2, 9, 1, 3, 0x400000+dataOff, dataOff, dataSz)  // .data (SHF_ALLOC|SHF_WRITE)
	writeSh(3, 15, 4, 2, 0x400000+relaOff, relaOff, relaSz) // .rela.dyn
	writeSh(4, 25, 3, 0, 0, shstrOf, uint64(len(shstr)))    // .shstrtab
	return buf
}

func TestPatchBinary_RestoresOriginalEvenWhenPromptMatchesTarget(t *testing.T) {
	stored, err := prompt.LoadPromptFile("linux", "grill-me", "")
	if err != nil {
		t.Fatalf("LoadPromptFile stored failed: %v", err)
	}
	fixed, err := prompt.LoadPromptFile("linux", "grill-me", ".fixed")
	if err != nil {
		t.Fatalf("LoadPromptFile fixed failed: %v", err)
	}

	origData := makeSyntheticELFForPatch(stored, "https://play.googleapis.com/log")
	// Simulate an already-patched binary that ALREADY has the exact target fixed prompt
	// plus a stale artifact from a prior patch run.
	patchedData := makeSyntheticELFForPatch(fixed, "http://0.0.0.0/logging-disabled")
	copy(patchedData[0x3e00:], "OLD_STALE_RELOC")

	tmpDir := t.TempDir()
	binPath := filepath.Join(tmpDir, "antigravity")
	origPath := binPath + ".original"
	if err := os.WriteFile(origPath, origData, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binPath, patchedData, 0755); err != nil {
		t.Fatal(err)
	}

	out, err := PatchBinary(binPath, false)
	if err != nil {
		t.Fatalf("PatchBinary failed: %v\nOutput:\n%s", err, out)
	}
	if !strings.Contains(out, "Restoring clean binary before patching") {
		t.Fatalf("expected backup restore before patching, output:\n%s", out)
	}

	finalData, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(finalData, []byte("OLD_STALE_RELOC")) {
		t.Fatalf("stale artifact remained — backup was not restored before patching")
	}
	if !bytes.Contains(finalData, fixed) {
		t.Fatalf("expected fixed prompt in final binary")
	}
	if !bytes.Contains(finalData, []byte("http://0.0.0.0/logging-disabled")) {
		t.Fatalf("expected disabled logging URL in final binary")
	}
}

func TestPatchBinary_DoesNotOverwriteOriginalWhenOnlyStringReplacementWasApplied(t *testing.T) {
	stored, err := prompt.LoadPromptFile("linux", "grill-me", "")
	if err != nil {
		t.Fatalf("LoadPromptFile stored failed: %v", err)
	}

	origData := makeSyntheticELFForPatch(stored, "https://play.googleapis.com/log")
	partialData := makeSyntheticELFForPatch(stored, "http://0.0.0.0/logging-disabled")

	tmpDir := t.TempDir()
	binPath := filepath.Join(tmpDir, "antigravity")
	origPath := binPath + ".original"
	if err := os.WriteFile(origPath, origData, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binPath, partialData, 0755); err != nil {
		t.Fatal(err)
	}

	out, err := PatchBinary(binPath, false)
	if err != nil {
		t.Fatalf("PatchBinary failed: %v\nOutput:\n%s", err, out)
	}
	if !strings.Contains(out, "Restoring clean binary before patching") {
		t.Fatalf("expected partial patch to restore from .original instead of overwriting .original, output:\n%s", out)
	}

	afterOrig, err := os.ReadFile(origPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(afterOrig, origData) {
		t.Fatalf(".original backup was overwritten by partially-patched binary")
	}
}
