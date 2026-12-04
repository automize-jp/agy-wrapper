package parser

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
)

const (
	elfProgLoad = 1
	elfPFlagX   = 1
	elfPFlagW   = 2

	elfShTypeProgbits = 1
	elfShFlagWrite    = 1
	elfShFlagAlloc    = 2
	elfShFlagExec     = 4
)

func isSafeELFRodataSection(name string) bool {
	return name == ".rodata" ||
		name == ".lrodata" ||
		strings.HasPrefix(name, ".rodata.") ||
		strings.HasPrefix(name, ".lrodata.")
}

func (info *BinaryInfo) parseELF() {
	d := info.Data
	if len(d) < 0x40 {
		return
	}
	e_phoff := binary.LittleEndian.Uint64(d[0x20:0x28])
	e_phentsize := binary.LittleEndian.Uint16(d[0x36:0x38])
	e_phnum := binary.LittleEndian.Uint16(d[0x38:0x3a])

	for i := 0; i < int(e_phnum); i++ {
		off := e_phoff + uint64(i)*uint64(e_phentsize)
		if int(off+40) > len(d) {
			break
		}
		p_type := binary.LittleEndian.Uint32(d[off : off+4])
		if p_type == elfProgLoad {
			p_flags := binary.LittleEndian.Uint32(d[off+4 : off+8])
			p_offset := binary.LittleEndian.Uint64(d[off+8 : off+16])
			p_vaddr := binary.LittleEndian.Uint64(d[off+16 : off+24])
			p_filesz := binary.LittleEndian.Uint64(d[off+32 : off+40])
			info.Segments = append(info.Segments, Segment{
				Name:       "PT_LOAD",
				FileOff:    p_offset,
				VAddr:      p_vaddr,
				Size:       p_filesz,
				Writable:   (p_flags & elfPFlagW) != 0,
				Executable: (p_flags & elfPFlagX) != 0,
			})
			if info.SegmentFlags == nil {
				info.SegmentFlags = make(map[uint64]uint32)
			}
			info.SegmentFlags[p_offset] = p_flags
		}
	}

	e_shoff := binary.LittleEndian.Uint64(d[0x28:0x30])
	e_shentsize := binary.LittleEndian.Uint16(d[0x3a:0x3c])
	e_shnum := binary.LittleEndian.Uint16(d[0x3c:0x3e])
	e_shstrndx := binary.LittleEndian.Uint16(d[0x3e:0x40])

	if e_shnum == 0 || e_shstrndx >= e_shnum {
		return
	}

	shstr_hdr := e_shoff + uint64(e_shstrndx)*uint64(e_shentsize)
	if int(shstr_hdr+40) > len(d) {
		return
	}
	shstr_offset := binary.LittleEndian.Uint64(d[shstr_hdr+24 : shstr_hdr+32])
	shstr_size := binary.LittleEndian.Uint64(d[shstr_hdr+32 : shstr_hdr+40])
	if int(shstr_offset+shstr_size) > len(d) {
		return
	}
	shstrtab := d[shstr_offset : shstr_offset+shstr_size]

	for i := 0; i < int(e_shnum); i++ {
		off := e_shoff + uint64(i)*uint64(e_shentsize)
		if int(off+40) > len(d) {
			break
		}
		sh_name_idx := binary.LittleEndian.Uint32(d[off : off+4])
		sh_type := binary.LittleEndian.Uint32(d[off+4 : off+8])
		sh_flags := binary.LittleEndian.Uint64(d[off+8 : off+16])
		sh_addr := binary.LittleEndian.Uint64(d[off+16 : off+24])
		sh_offset := binary.LittleEndian.Uint64(d[off+24 : off+32])
		sh_size := binary.LittleEndian.Uint64(d[off+32 : off+40])

		var name string
		if int(sh_name_idx) < len(shstrtab) {
			if end := bytes.IndexByte(shstrtab[sh_name_idx:], 0x00); end != -1 {
				name = string(shstrtab[sh_name_idx : int(sh_name_idx)+end])
			}
		}

		if name == ".rela.dyn" {
			info.RelaDynOff = sh_offset
			info.RelaDynSz = sh_size
		}

		if sh_type == elfShTypeProgbits && (sh_flags&elfShFlagExec) != 0 && sh_size > 0 {
			info.ForbiddenRegions = append(info.ForbiddenRegions, FileRange{
				Name:    name,
				FileOff: sh_offset,
				Size:    sh_size,
			})
			continue
		}

		if sh_type == elfShTypeProgbits &&
			(sh_flags&elfShFlagAlloc) != 0 &&
			(sh_flags&elfShFlagWrite) == 0 &&
			(sh_flags&elfShFlagExec) == 0 &&
			isSafeELFRodataSection(name) &&
			sh_size >= 128 {
			seg, ok := info.FindSegment(sh_offset, sh_size)
			if ok && !seg.Writable {
				info.RodataRegions = append(info.RodataRegions, RodataRegion{
					Name:    name,
					FileOff: sh_offset,
					Size:    sh_size,
					VAddr:   sh_addr,
				})
			}
		}
	}
}

func (info *BinaryInfo) findRefELF(promptVA uint64, expectedLen uint64) ([]PatchTarget, uint64, error) {
	d := info.Data
	n := int(info.RelaDynSz / 24)
	for i := 0; i < n; i++ {
		off := int(info.RelaDynOff) + i*24
		if off+24 > len(d) {
			break
		}
		rInfo := binary.LittleEndian.Uint64(d[off+8 : off+16])
		rType := uint32(rInfo & 0xFFFFFFFF)
		if rType != 8 { // R_X86_64_RELATIVE
			continue
		}
		rAddend := binary.LittleEndian.Uint64(d[off+16 : off+24])
		if rAddend != promptVA {
			continue
		}
		rOffsetVA := binary.LittleEndian.Uint64(d[off : off+8])
		foff, ok := info.VAToFile(rOffsetVA)
		if !ok || int(foff+16) > len(d) {
			continue
		}
		oldLen := binary.LittleEndian.Uint64(d[foff+8 : foff+16])
		diff := int64(oldLen) - int64(expectedLen)
		if diff < 0 {
			diff = -diff
		}
		maxDiff := int64(expectedLen)
		if maxDiff < 5000 {
			maxDiff = 5000
		}
		if diff < maxDiff {
			targets := []PatchTarget{
				{Kind: "rela_addend", Offset: uint64(off + 16)},
				{Kind: "string_len", Offset: foff + 8},
			}
			return targets, oldLen, nil
		}
	}
	return nil, 0, errors.New("string reference not found in .rela.dyn")
}
