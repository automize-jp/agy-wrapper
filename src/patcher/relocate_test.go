package patcher

import (
	"bytes"
	"encoding/binary"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"os"

	"agy-wrapper/src/parser"
)

func makeSyntheticMachOWithRodataAndLinkedit(roZeroFill bool) []byte {
	const (
		textOff = 0x1000
		textSz  = 0x1000
		roOff   = 0x2000
		roSz    = 0x2000
		dataOff = 0x4000
		dataSz  = 0x2000
		linkOff = 0x6000
		linkSz  = 0x2000
	)
	buf := make([]byte, linkOff+linkSz)
	binary.LittleEndian.PutUint32(buf[0:4], 0xfeedfacf)
	binary.LittleEndian.PutUint32(buf[16:20], 4)

	off := 32
	binary.LittleEndian.PutUint32(buf[off:], 0x19) // LC_SEGMENT_64
	binary.LittleEndian.PutUint32(buf[off+4:], 232)
	copy(buf[off+8:off+24], "__TEXT")
	binary.LittleEndian.PutUint64(buf[off+24:], 0x100000000)
	binary.LittleEndian.PutUint64(buf[off+32:], roOff+roSz)
	binary.LittleEndian.PutUint64(buf[off+40:], 0)
	binary.LittleEndian.PutUint64(buf[off+48:], roOff+roSz)
	binary.LittleEndian.PutUint32(buf[off+56:], 5)
	binary.LittleEndian.PutUint32(buf[off+60:], 5)
	binary.LittleEndian.PutUint32(buf[off+64:], 2)

	sec0 := off + 72
	copy(buf[sec0:sec0+16], "__text")
	copy(buf[sec0+16:sec0+32], "__TEXT")
	binary.LittleEndian.PutUint64(buf[sec0+32:], 0x100000000+textOff)
	binary.LittleEndian.PutUint64(buf[sec0+40:], textSz)
	binary.LittleEndian.PutUint32(buf[sec0+48:], textOff)
	binary.LittleEndian.PutUint32(buf[sec0+64:], 0x80000000)

	sec1 := sec0 + 80
	copy(buf[sec1:sec1+16], "__rodata")
	copy(buf[sec1+16:sec1+32], "__TEXT")
	binary.LittleEndian.PutUint64(buf[sec1+32:], 0x100000000+roOff)
	binary.LittleEndian.PutUint64(buf[sec1+40:], roSz)
	binary.LittleEndian.PutUint32(buf[sec1+48:], roOff)
	off += 232

	binary.LittleEndian.PutUint32(buf[off:], 0x19)
	binary.LittleEndian.PutUint32(buf[off+4:], 72)
	copy(buf[off+8:off+24], "__DATA")
	binary.LittleEndian.PutUint64(buf[off+24:], 0x100000000+dataOff)
	binary.LittleEndian.PutUint64(buf[off+32:], dataSz)
	binary.LittleEndian.PutUint64(buf[off+40:], dataOff)
	binary.LittleEndian.PutUint64(buf[off+48:], dataSz)
	binary.LittleEndian.PutUint32(buf[off+56:], 3)
	binary.LittleEndian.PutUint32(buf[off+60:], 3)
	off += 72

	binary.LittleEndian.PutUint32(buf[off:], 0x19)
	binary.LittleEndian.PutUint32(buf[off+4:], 72)
	copy(buf[off+8:off+24], "__LINKEDIT")
	binary.LittleEndian.PutUint64(buf[off+24:], 0x100000000+linkOff)
	binary.LittleEndian.PutUint64(buf[off+32:], linkSz)
	binary.LittleEndian.PutUint64(buf[off+40:], linkOff)
	binary.LittleEndian.PutUint64(buf[off+48:], linkSz)
	binary.LittleEndian.PutUint32(buf[off+56:], 1)
	binary.LittleEndian.PutUint32(buf[off+60:], 1)
	off += 72

	binary.LittleEndian.PutUint32(buf[off:], 0x1d) // LC_CODE_SIGNATURE
	binary.LittleEndian.PutUint32(buf[off+4:], 16)
	binary.LittleEndian.PutUint32(buf[off+8:], linkOff+0x200)
	binary.LittleEndian.PutUint32(buf[off+12:], linkSz-0x200)

	if !roZeroFill {
		// Fill __rodata with non-zero bytes so only __DATA and __LINKEDIT have large zero runs.
		for i := roOff; i < roOff+roSz; i++ {
			buf[i] = 0xAA
		}
	}
	return buf
}

func TestFindNullRegion_NeverFallsBackToWritableOrLinkedit(t *testing.T) {
	buf := makeSyntheticMachOWithRodataAndLinkedit(false)
	info, err := parser.ParseBinary(buf)
	if err != nil {
		t.Fatalf("ParseBinary failed: %v", err)
	}

	start, end, found := FindNullRegion(info, buf, 512)
	if found {
		t.Fatalf("expected FindNullRegion to fail when __TEXT,__rodata is full, but it returned [%#x, %#x)", start, end)
	}
}

func TestApplyContent_RelocatesIntoRodataNotLinkeditOrWritable(t *testing.T) {
	buf := makeSyntheticMachOWithRodataAndLinkedit(true)
	// Leave ~2.7KB zero gap at 0x2100..0x2c00 inside __rodata,
	// while __DATA and __LINKEDIT have full 8KB zero runs.
	oldPrompt := []byte("<GRILL_ME>\nshort\n</GRILL_ME>")
	promptOff := 0x2020
	copy(buf[promptOff:], oldPrompt)
	for i := 0x2020 + len(oldPrompt); i < 0x2100; i++ {
		buf[i] = 0x55
	}
	for i := 0x2c00; i < 0x4000; i++ {
		buf[i] = 0x55
	}

	// Write Go string header {VA, len} in __DATA at 0x4100
	binary.LittleEndian.PutUint64(buf[0x4100:], 0x100000000+uint64(promptOff))
	binary.LittleEndian.PutUint64(buf[0x4108:], uint64(len(oldPrompt)))

	info, err := parser.ParseBinary(buf)
	if err != nil {
		t.Fatalf("ParseBinary failed: %v", err)
	}

	newPrompt := bytes.Repeat([]byte("X"), 512)
	if _, err := ApplyContent(buf, info, promptOff, promptOff+len(oldPrompt), newPrompt, false); err != nil {
		t.Fatalf("ApplyContent failed: %v", err)
	}

	newPtr := binary.LittleEndian.Uint64(buf[0x4100:])
	newLen := binary.LittleEndian.Uint64(buf[0x4108:])
	if newLen != uint64(len(newPrompt)) {
		t.Fatalf("expected newLen=%d, got %d", len(newPrompt), newLen)
	}
	newOff, ok := info.VAToFile(newPtr)
	if !ok {
		t.Fatalf("newPtr 0x%x not mapped", newPtr)
	}
	if newOff < 0x2100 || newOff+newLen > 0x2c00 {
		t.Fatalf("relocated offset 0x%x outside expected __TEXT,__rodata null region [0x2100, 0x2c00)", newOff)
	}
	if !bytes.Equal(buf[newOff:newOff+newLen], newPrompt) {
		t.Fatalf("relocated bytes mismatch")
	}
	for i := 0x6000; i < 0x8000; i++ {
		if buf[i] != 0 {
			t.Fatalf("__LINKEDIT modified at 0x%x", i)
		}
	}
}

func TestApplyContent_RejectsWritableSourcePrompt(t *testing.T) {
	buf := makeSyntheticMachOWithRodataAndLinkedit(true)
	promptBytes := []byte("<GRILL_ME>\nin data\n</GRILL_ME>")
	copy(buf[0x4200:], promptBytes)

	info, err := parser.ParseBinary(buf)
	if err != nil {
		t.Fatalf("ParseBinary failed: %v", err)
	}

	if _, err := ApplyContent(buf, info, 0x4200, 0x4200+len(promptBytes), []byte("short"), false); err == nil || !strings.Contains(err.Error(), "writable") {
		t.Fatalf("expected writable error when source prompt is in __DATA, got: %v", err)
	}
}

func TestReplaceStringInPlaceVerified_RejectsWritableMatch(t *testing.T) {
	buf := makeSyntheticMachOWithRodataAndLinkedit(true)
	oldStr := "https://play.googleapis.com/log"
	newStr := "http://0.0.0.0/logging-disabled"
	copy(buf[0x4500:], oldStr)

	info, err := parser.ParseBinary(buf)
	if err != nil {
		t.Fatalf("ParseBinary failed: %v", err)
	}

	if _, _, err := replaceStringInPlace(buf, info, oldStr, newStr, false); err == nil || !strings.Contains(err.Error(), "writable") {
		t.Fatalf("expected writable rejection, got: %v", err)
	}
}

func TestValidateBackup_AllowsMachOResignedLinkeditSizeDelta(t *testing.T) {
	tmpDir := t.TempDir()
	realPath := filepath.Join(tmpDir, "agy")
	origPath := filepath.Join(tmpDir, "agy.original")

	origData := makeSyntheticMachOWithRodataAndLinkedit(true)
	stored := []byte("<GRILL_ME>\nOriginal\n</GRILL_ME>")
	copy(origData[0x2020:], stored)

	realData := make([]byte, len(origData)-1024)
	copy(realData, origData[:len(realData)])
	binary.LittleEndian.PutUint64(realData[32+232+72+32:], 0x2000-1024)
	binary.LittleEndian.PutUint64(realData[32+232+72+48:], 0x2000-1024)
	binary.LittleEndian.PutUint32(realData[32+232+72+72+12:], 0x2000-0x200-1024)
	copy(realData[0x2020:], []byte("<GRILL_ME>\nPatched \n</GRILL_ME>"))

	_ = os.WriteFile(realPath, realData, 0755)
	_ = os.WriteFile(origPath, origData, 0755)

	ok, reason := ValidateBackup(realPath, origPath, realData, origData, stored)
	if !ok {
		t.Fatalf("expected ValidateBackup to allow Mach-O ad-hoc codesign __LINKEDIT delta, failed: %s", reason)
	}
}

func TestSignMachOFile_Darwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("codesign test only applies to macOS")
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable failed: %v", err)
	}
	raw, err := os.ReadFile(exe)
	if err != nil {
		t.Fatalf("read test executable failed: %v", err)
	}

	copyPath := filepath.Join(t.TempDir(), "test-macho-bin")
	if err := os.WriteFile(copyPath, raw, 0755); err != nil {
		t.Fatalf("write copy failed: %v", err)
	}

	msg, err := SignMachOFile("macho", copyPath)
	if err != nil {
		t.Fatalf("SignMachOFile failed: %v", err)
	}
	if !strings.Contains(msg, "codesign") {
		t.Fatalf("expected codesign confirmation message, got: %q", msg)
	}
}
