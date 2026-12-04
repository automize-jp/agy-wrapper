package parser

import (
	"bytes"
	"encoding/binary"
	"errors"
)

const (
	machoCmdSegment32     = 0x1
	machoCmdSegment64     = 0x19
	machoCmdCodeSignature = 0x1d
	machoCmdFuncStarts    = 0x26
	machoCmdDataInCode    = 0x29

	machoProtWrite = 0x2
	machoProtExec  = 0x4

	machoAttrPureInstr = 0x80000000
	machoAttrSomeInstr = 0x00000400
)

func trimCStr(b []byte) string {
	if idx := bytes.IndexByte(b, 0); idx >= 0 {
		return string(b[:idx])
	}
	return string(b)
}

func (info *BinaryInfo) parseMachO() {
	d := info.Data
	headerSize := uint32(32)
	if info.Format == "macho32" {
		headerSize = 28
	}
	if len(d) < int(headerSize) {
		return
	}

	ncmds := binary.LittleEndian.Uint32(d[16:20])
	off := headerSize
	for i := uint32(0); i < ncmds; i++ {
		if int(off+8) > len(d) {
			break
		}
		cmd := binary.LittleEndian.Uint32(d[off : off+4])
		cmdsize := binary.LittleEndian.Uint32(d[off+4 : off+8])
		if cmdsize < 8 || int(off+cmdsize) > len(d) {
			break
		}

		switch cmd {
		case machoCmdSegment64:
			info.parseMachOSegment64(off, cmdsize)
		case machoCmdSegment32:
			info.parseMachOSegment32(off, cmdsize)
		case machoCmdCodeSignature, machoCmdFuncStarts, machoCmdDataInCode:
			if cmdsize >= 16 {
				dataoff := uint64(binary.LittleEndian.Uint32(d[off+8 : off+12]))
				datasize := uint64(binary.LittleEndian.Uint32(d[off+12 : off+16]))
				info.ForbiddenRegions = append(info.ForbiddenRegions, FileRange{
					Name:    "macho_linkedit_blob",
					FileOff: dataoff,
					Size:    datasize,
				})
			}
		}
		off += cmdsize
	}
}

func (info *BinaryInfo) parseMachOSegment64(off, cmdsize uint32) {
	d := info.Data
	if cmdsize < 72 || int(off+72) > len(d) {
		return
	}
	segname := trimCStr(d[off+8 : off+24])
	vmaddr := binary.LittleEndian.Uint64(d[off+24 : off+32])
	fileoff := binary.LittleEndian.Uint64(d[off+40 : off+48])
	filesize := binary.LittleEndian.Uint64(d[off+48 : off+56])
	maxprot := binary.LittleEndian.Uint32(d[off+56 : off+60])
	initprot := binary.LittleEndian.Uint32(d[off+60 : off+64])
	nsects := binary.LittleEndian.Uint32(d[off+64 : off+68])

	writable := (initprot&machoProtWrite) != 0 || (maxprot&machoProtWrite) != 0
	executable := (initprot&machoProtExec) != 0 || (maxprot&machoProtExec) != 0

	info.recordMachOSegment(segname, fileoff, vmaddr, filesize, initprot, writable, executable)

	secBase := off + 72
	for j := uint32(0); j < nsects; j++ {
		secOff := secBase + j*80
		if secOff+80 > off+cmdsize || int(secOff+80) > len(d) {
			break
		}
		sectname := trimCStr(d[secOff : secOff+16])
		secSegName := trimCStr(d[secOff+16 : secOff+32])
		saddr := binary.LittleEndian.Uint64(d[secOff+32 : secOff+40])
		ssize := binary.LittleEndian.Uint64(d[secOff+40 : secOff+48])
		sfoff := uint64(binary.LittleEndian.Uint32(d[secOff+48 : secOff+52]))
		sflags := binary.LittleEndian.Uint32(d[secOff+64 : secOff+68])
		info.recordMachOSection(segname, writable, secSegName, sectname, sfoff, saddr, ssize, sflags)
	}
}

func (info *BinaryInfo) parseMachOSegment32(off, cmdsize uint32) {
	d := info.Data
	if cmdsize < 56 || int(off+56) > len(d) {
		return
	}
	segname := trimCStr(d[off+8 : off+24])
	vmaddr := uint64(binary.LittleEndian.Uint32(d[off+24 : off+28]))
	fileoff := uint64(binary.LittleEndian.Uint32(d[off+32 : off+36]))
	filesize := uint64(binary.LittleEndian.Uint32(d[off+36 : off+40]))
	maxprot := binary.LittleEndian.Uint32(d[off+40 : off+44])
	initprot := binary.LittleEndian.Uint32(d[off+44 : off+48])
	nsects := binary.LittleEndian.Uint32(d[off+48 : off+52])

	writable := (initprot&machoProtWrite) != 0 || (maxprot&machoProtWrite) != 0
	executable := (initprot&machoProtExec) != 0 || (maxprot&machoProtExec) != 0

	info.recordMachOSegment(segname, fileoff, vmaddr, filesize, initprot, writable, executable)

	secBase := off + 56
	for j := uint32(0); j < nsects; j++ {
		secOff := secBase + j*68
		if secOff+68 > off+cmdsize || int(secOff+68) > len(d) {
			break
		}
		sectname := trimCStr(d[secOff : secOff+16])
		secSegName := trimCStr(d[secOff+16 : secOff+32])
		saddr := uint64(binary.LittleEndian.Uint32(d[secOff+32 : secOff+36]))
		ssize := uint64(binary.LittleEndian.Uint32(d[secOff+36 : secOff+40]))
		sfoff := uint64(binary.LittleEndian.Uint32(d[secOff+40 : secOff+44]))
		sflags := binary.LittleEndian.Uint32(d[secOff+56 : secOff+60])
		info.recordMachOSection(segname, writable, secSegName, sectname, sfoff, saddr, ssize, sflags)
	}
}

func (info *BinaryInfo) recordMachOSegment(name string, fileoff, vmaddr, filesize uint64, initprot uint32, writable, executable bool) {
	info.Segments = append(info.Segments, Segment{
		Name:       name,
		FileOff:    fileoff,
		VAddr:      vmaddr,
		Size:       filesize,
		Writable:   writable,
		Executable: executable,
	})
	if info.SegmentFlags == nil {
		info.SegmentFlags = make(map[uint64]uint32)
	}
	info.SegmentFlags[fileoff] = initprot

	// Never treat __LINKEDIT (codesign/symtab/dyld blobs) or writable segments as patchable.
	if name == "__LINKEDIT" && filesize > 0 {
		info.ForbiddenRegions = append(info.ForbiddenRegions, FileRange{
			Name:    "__LINKEDIT",
			FileOff: fileoff,
			Size:    filesize,
		})
	}
}

func (info *BinaryInfo) recordMachOSection(segname string, segWritable bool, secSegName, sectname string, sfoff, saddr, ssize uint64, sflags uint32) {
	if ssize == 0 || sfoff == 0 {
		return
	}
	isCode := (sflags&machoAttrPureInstr) != 0 || (sflags&machoAttrSomeInstr) != 0 ||
		sectname == "__text" || sectname == "__stubs" || sectname == "__stub_helper"
	if isCode {
		info.ForbiddenRegions = append(info.ForbiddenRegions, FileRange{
			Name:    segname + "," + sectname,
			FileOff: sfoff,
			Size:    ssize,
		})
		return
	}

	// Only __TEXT,__rodata is whitelisted for read-only relocation.
	// __LINKEDIT, __DATA*, __lrodata_gopcln, __go_type, __unwind_info, etc. are excluded.
	if !segWritable && segname == "__TEXT" && secSegName == "__TEXT" && sectname == "__rodata" && ssize >= 128 {
		info.RodataRegions = append(info.RodataRegions, RodataRegion{
			Name:    "__TEXT,__rodata",
			FileOff: sfoff,
			Size:    ssize,
			VAddr:   saddr,
		})
	}
}

func (info *BinaryInfo) findRefMachO(promptVA uint64, expectedLen uint64) ([]PatchTarget, uint64, error) {
	vaBytes := make([]byte, 8)
	binary.LittleEndian.PutUint64(vaBytes, promptVA)
	d := info.Data

	for _, seg := range info.Segments {
		if seg.Name == "__PAGEZERO" || seg.Name == "__TEXT" || seg.Name == "__LINKEDIT" || seg.FileOff == 0 || seg.Size < 16 {
			continue
		}
		segStart := int(seg.FileOff)
		segEnd := int(seg.FileOff + seg.Size)
		if segEnd > len(d) {
			segEnd = len(d)
		}
		idx := segStart
		for idx < segEnd {
			pos := bytes.Index(d[idx:segEnd], vaBytes)
			if pos < 0 {
				break
			}
			absPos := idx + pos
			if absPos+16 <= len(d) {
				oldLen := binary.LittleEndian.Uint64(d[absPos+8 : absPos+16])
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
						{Kind: "ptr_value", Offset: uint64(absPos)},
						{Kind: "string_len", Offset: uint64(absPos + 8)},
					}
					return targets, oldLen, nil
				}
			}
			idx = absPos + 1
		}
	}
	return nil, 0, errors.New("string reference not found in Mach-O __DATA")
}
