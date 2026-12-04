package parser

import (
	"encoding/binary"
	"strings"
	"testing"
)

func buildTestMachO64(textOff, textSz, roOff, roSz, dataOff, dataSz, linkOff, linkSz, sigOff, sigSz uint32) []byte {
	total := linkOff + linkSz + 128
	buf := make([]byte, total)

	// Mach-O 64 header (32 bytes)
	binary.LittleEndian.PutUint32(buf[0:4], 0xfeedfacf)
	binary.LittleEndian.PutUint32(buf[16:20], 4) // ncmds: __TEXT, __DATA, __LINKEDIT, LC_CODE_SIGNATURE

	off := 32

	// 1. __TEXT segment with 2 sections (__text, __rodata): 72 + 2*80 = 232 bytes
	binary.LittleEndian.PutUint32(buf[off:], machoCmdSegment64)
	binary.LittleEndian.PutUint32(buf[off+4:], 232)
	copy(buf[off+8:off+24], "__TEXT")
	binary.LittleEndian.PutUint64(buf[off+24:], 0x100000000)
	binary.LittleEndian.PutUint64(buf[off+32:], uint64(roOff+roSz))
	binary.LittleEndian.PutUint64(buf[off+40:], 0)
	binary.LittleEndian.PutUint64(buf[off+48:], uint64(roOff+roSz))
	binary.LittleEndian.PutUint32(buf[off+56:], 5) // maxprot R|X
	binary.LittleEndian.PutUint32(buf[off+60:], 5) // initprot R|X
	binary.LittleEndian.PutUint32(buf[off+64:], 2) // nsects

	sec0 := off + 72
	copy(buf[sec0:sec0+16], "__text")
	copy(buf[sec0+16:sec0+32], "__TEXT")
	binary.LittleEndian.PutUint64(buf[sec0+32:], 0x100000000+uint64(textOff))
	binary.LittleEndian.PutUint64(buf[sec0+40:], uint64(textSz))
	binary.LittleEndian.PutUint32(buf[sec0+48:], textOff)
	binary.LittleEndian.PutUint32(buf[sec0+64:], machoAttrPureInstr)

	sec1 := sec0 + 80
	copy(buf[sec1:sec1+16], "__rodata")
	copy(buf[sec1+16:sec1+32], "__TEXT")
	binary.LittleEndian.PutUint64(buf[sec1+32:], 0x100000000+uint64(roOff))
	binary.LittleEndian.PutUint64(buf[sec1+40:], uint64(roSz))
	binary.LittleEndian.PutUint32(buf[sec1+48:], roOff)
	off += 232

	// 2. __DATA segment (writable, 0 sections): 72 bytes
	binary.LittleEndian.PutUint32(buf[off:], machoCmdSegment64)
	binary.LittleEndian.PutUint32(buf[off+4:], 72)
	copy(buf[off+8:off+24], "__DATA")
	binary.LittleEndian.PutUint64(buf[off+24:], 0x100000000+uint64(dataOff))
	binary.LittleEndian.PutUint64(buf[off+32:], uint64(dataSz))
	binary.LittleEndian.PutUint64(buf[off+40:], uint64(dataOff))
	binary.LittleEndian.PutUint64(buf[off+48:], uint64(dataSz))
	binary.LittleEndian.PutUint32(buf[off+56:], 3) // maxprot R|W
	binary.LittleEndian.PutUint32(buf[off+60:], 3) // initprot R|W
	off += 72

	// 3. __LINKEDIT segment (read-only, 0 sections): 72 bytes
	binary.LittleEndian.PutUint32(buf[off:], machoCmdSegment64)
	binary.LittleEndian.PutUint32(buf[off+4:], 72)
	copy(buf[off+8:off+24], "__LINKEDIT")
	binary.LittleEndian.PutUint64(buf[off+24:], 0x100000000+uint64(linkOff))
	binary.LittleEndian.PutUint64(buf[off+32:], uint64(linkSz))
	binary.LittleEndian.PutUint64(buf[off+40:], uint64(linkOff))
	binary.LittleEndian.PutUint64(buf[off+48:], uint64(linkSz))
	binary.LittleEndian.PutUint32(buf[off+56:], 1) // maxprot R
	binary.LittleEndian.PutUint32(buf[off+60:], 1) // initprot R
	off += 72

	// 4. LC_CODE_SIGNATURE (16 bytes)
	binary.LittleEndian.PutUint32(buf[off:], machoCmdCodeSignature)
	binary.LittleEndian.PutUint32(buf[off+4:], 16)
	binary.LittleEndian.PutUint32(buf[off+8:], sigOff)
	binary.LittleEndian.PutUint32(buf[off+12:], sigSz)

	return buf
}

func TestParseMachO_ExcludesLinkeditAndWritableFromRodata(t *testing.T) {
	buf := buildTestMachO64(
		0x1000, 0x1000, // __text
		0x2000, 0x1000, // __rodata
		0x3000, 0x1000, // __DATA
		0x4000, 0x1000, // __LINKEDIT
		0x4200, 0xe00, // LC_CODE_SIGNATURE
	)

	info, err := ParseBinary(buf)
	if err != nil {
		t.Fatalf("ParseBinary failed: %v", err)
	}
	if len(info.RodataRegions) != 1 {
		t.Fatalf("expected exactly 1 rodata region (__TEXT,__rodata), got %d: %+v", len(info.RodataRegions), info.RodataRegions)
	}
	reg := info.RodataRegions[0]
	if reg.Name != "__TEXT,__rodata" || reg.FileOff != 0x2000 || reg.Size != 0x1000 {
		t.Fatalf("unexpected rodata region: %+v", reg)
	}

	if err := info.ValidateRelocationRange(0x2100, 256); err != nil {
		t.Fatalf("expected __TEXT,__rodata range to pass validation, got: %v", err)
	}
	for _, tc := range []struct {
		name   string
		off    uint64
		size   uint64
		substr string
	}{
		{"executable __text", 0x1100, 64, "forbidden"},
		{"writable __DATA", 0x3100, 64, "writable"},
		{"__LINKEDIT", 0x4050, 64, "forbidden"},
		{"LC_CODE_SIGNATURE", 0x4300, 64, "forbidden"},
		{"trailing EOF outside segments", 0x5010, 64, "outside segment"},
	} {
		err := info.ValidateRelocationRange(tc.off, tc.size)
		if err == nil || !strings.Contains(err.Error(), tc.substr) {
			t.Fatalf("%s: expected error containing %q, got %v", tc.name, tc.substr, err)
		}
	}
}

func TestParseELF_NoSegmentFallbackWhenRodataMissing(t *testing.T) {
	// Stripped ELF with a single read-only PT_LOAD segment and no section headers
	buf := make([]byte, 0x2000)
	copy(buf[:4], "\x7fELF")
	binary.LittleEndian.PutUint64(buf[0x20:], 0x40) // e_phoff
	binary.LittleEndian.PutUint16(buf[0x36:], 56)   // e_phentsize
	binary.LittleEndian.PutUint16(buf[0x38:], 1)    // e_phnum

	ph := 0x40
	binary.LittleEndian.PutUint32(buf[ph:], elfProgLoad)
	binary.LittleEndian.PutUint32(buf[ph+4:], 4) // PF_R only
	binary.LittleEndian.PutUint64(buf[ph+8:], 0)
	binary.LittleEndian.PutUint64(buf[ph+16:], 0x400000)
	binary.LittleEndian.PutUint64(buf[ph+32:], 0x2000)

	info, err := ParseBinary(buf)
	if err != nil {
		t.Fatalf("ParseBinary failed: %v", err)
	}
	if len(info.RodataRegions) != 0 {
		t.Fatalf("expected 0 RodataRegions without .rodata section, got %+v", info.RodataRegions)
	}
	if err := info.ValidateRelocationRange(0x100, 64); err == nil {
		t.Fatalf("expected relocation validation to fail when no whitelisted .rodata section exists")
	}
}

func TestParsePE_WhitelistsOnlyRdata(t *testing.T) {
	peOff := uint32(0x80)
	optHdrSize := uint16(0xf0)
	numSections := uint16(4)
	secBase := peOff + 4 + 20 + uint32(optHdrSize)
	buf := make([]byte, 0x6000)

	copy(buf[0:2], "MZ")
	binary.LittleEndian.PutUint32(buf[0x3c:], peOff)
	copy(buf[peOff:peOff+4], "PE\x00\x00")
	binary.LittleEndian.PutUint16(buf[peOff+6:], numSections)
	binary.LittleEndian.PutUint16(buf[peOff+20:], optHdrSize)
	binary.LittleEndian.PutUint16(buf[peOff+24:], 0x20b) // PE32+
	binary.LittleEndian.PutUint64(buf[peOff+48:], 0x140000000)

	writeSec := func(idx uint32, name string, va, rawSz, rawOff, chars uint32) {
		off := secBase + idx*40
		copy(buf[off:off+8], name)
		binary.LittleEndian.PutUint32(buf[off+12:], va)
		binary.LittleEndian.PutUint32(buf[off+16:], rawSz)
		binary.LittleEndian.PutUint32(buf[off+20:], rawOff)
		binary.LittleEndian.PutUint32(buf[off+36:], chars)
	}

	writeSec(0, ".text", 0x1000, 0x1000, 0x1000, peSecMemRead|peSecMemExecute)
	writeSec(1, ".rdata", 0x2000, 0x1000, 0x2000, peSecMemRead)
	writeSec(2, ".data", 0x3000, 0x1000, 0x3000, peSecMemRead|peSecMemWrite)
	writeSec(3, ".reloc", 0x4000, 0x1000, 0x4000, peSecMemRead|peSecMemDiscard)

	info, err := ParseBinary(buf)
	if err != nil {
		t.Fatalf("ParseBinary failed: %v", err)
	}
	if len(info.RodataRegions) != 1 || info.RodataRegions[0].Name != ".rdata" {
		t.Fatalf("expected only .rdata in RodataRegions, got %+v", info.RodataRegions)
	}
	if err := info.ValidateRelocationRange(0x2100, 128); err != nil {
		t.Fatalf("expected .rdata range to pass, got: %v", err)
	}
	for _, off := range []uint64{0x1100, 0x3100, 0x4100} {
		if err := info.ValidateRelocationRange(off, 128); err == nil {
			t.Fatalf("expected offset 0x%x to be rejected", off)
		}
	}
}
