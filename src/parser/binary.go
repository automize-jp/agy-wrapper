package parser

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
)

// Segment describes a loadable binary segment and its protection flags.
type Segment struct {
	Name       string
	FileOff    uint64
	VAddr      uint64
	Size       uint64
	Writable   bool
	Executable bool
}

// PESection describes a COFF/PE section header.
type PESection struct {
	FileOff         uint64
	VAddr           uint64
	Size            uint64
	Name            string
	Characteristics uint32
}

// RodataRegion describes a verified read-only data section eligible for relocation.
type RodataRegion struct {
	Name    string
	FileOff uint64
	Size    uint64
	VAddr   uint64
}

// FileRange describes an inclusive-start, exclusive-size byte span inside the binary.
type FileRange struct {
	Name    string
	FileOff uint64
	Size    uint64
}

// PatchTarget describes a pointer or length field to update when relocating a string.
type PatchTarget struct {
	Kind   string
	Offset uint64
}

// BinaryInfo holds parsed segments, sections, and safety metadata for a binary.
type BinaryInfo struct {
	Format           string // "pe", "elf", "macho", "macho32"
	Segments         []Segment
	SegmentFlags     map[uint64]uint32
	RodataRegions    []RodataRegion
	ForbiddenRegions []FileRange
	PESections       []PESection
	RelaDynOff       uint64
	RelaDynSz        uint64
	ImageBase        uint64
	Data             []byte
}

// ParseBinary detects the executable format and parses segments and safe read-only sections.
func ParseBinary(d []byte) (*BinaryInfo, error) {
	info := &BinaryInfo{Data: d}
	if len(d) >= 4 && bytes.Equal(d[:4], []byte("\x7fELF")) {
		info.Format = "elf"
		info.parseELF()
	} else if len(d) >= 4 && bytes.Equal(d[:4], []byte("\xcf\xfa\xed\xfe")) {
		info.Format = "macho"
		info.parseMachO()
	} else if len(d) >= 4 && bytes.Equal(d[:4], []byte("\xce\xfa\xed\xfe")) {
		info.Format = "macho32"
		info.parseMachO()
	} else if len(d) > 0x40 && bytes.Equal(d[:2], []byte("MZ")) {
		peOff := binary.LittleEndian.Uint32(d[0x3C : 0x3C+4])
		if int(peOff+4) <= len(d) && bytes.Equal(d[peOff:peOff+4], []byte("PE\x00\x00")) {
			info.Format = "pe"
			info.parsePE(peOff)
		}
	}
	if info.Format == "" {
		return nil, errors.New("unknown binary format")
	}
	return info, nil
}

// FileToVA converts a file offset to its mapped virtual address.
func (info *BinaryInfo) FileToVA(foff uint64) (uint64, bool) {
	for _, seg := range info.Segments {
		if foff >= seg.FileOff && foff < seg.FileOff+seg.Size {
			return seg.VAddr + (foff - seg.FileOff), true
		}
	}
	return 0, false
}

// VAToFile converts a virtual address to its backing file offset.
func (info *BinaryInfo) VAToFile(va uint64) (uint64, bool) {
	for _, seg := range info.Segments {
		if va >= seg.VAddr && va < seg.VAddr+seg.Size {
			return seg.FileOff + (va - seg.VAddr), true
		}
	}
	return 0, false
}

// Platform returns the OS platform name corresponding to the binary format.
func (info *BinaryInfo) Platform() string {
	switch info.Format {
	case "pe":
		return "windows"
	case "elf":
		return "linux"
	case "macho", "macho32":
		return "macos"
	}
	return "unknown"
}

// FindStringRef locates the Go string header (pointer + length) referencing promptVA.
func (info *BinaryInfo) FindStringRef(promptVA uint64, expectedLen uint64) ([]PatchTarget, uint64, error) {
	if info.Format == "pe" {
		return info.findRefPE(promptVA, expectedLen)
	} else if info.Format == "elf" && info.RelaDynSz > 0 {
		return info.findRefELF(promptVA, expectedLen)
	} else if info.Format == "macho" || info.Format == "macho32" {
		return info.findRefMachO(promptVA, expectedLen)
	}
	return nil, 0, errors.New("unsupported binary format or missing relocation metadata")
}

// FindSegment returns the segment that fully contains [fileOff, fileOff+length).
func (info *BinaryInfo) FindSegment(fileOff, length uint64) (Segment, bool) {
	if length == 0 || fileOff > ^uint64(0)-length {
		return Segment{}, false
	}
	end := fileOff + length
	for _, seg := range info.Segments {
		if seg.Size == 0 || seg.FileOff > ^uint64(0)-seg.Size {
			continue
		}
		if fileOff >= seg.FileOff && end <= seg.FileOff+seg.Size {
			return seg, true
		}
	}
	return Segment{}, false
}

// IsInRodata reports whether [fileOff, fileOff+length) lies inside a whitelisted RodataRegion.
func (info *BinaryInfo) IsInRodata(fileOff, length uint64) bool {
	if length == 0 || fileOff > ^uint64(0)-length {
		return false
	}
	end := fileOff + length
	for _, reg := range info.RodataRegions {
		if reg.Size == 0 || reg.FileOff > ^uint64(0)-reg.Size {
			continue
		}
		if fileOff >= reg.FileOff && end <= reg.FileOff+reg.Size {
			return true
		}
	}
	return false
}

func (info *BinaryInfo) overlapsForbidden(fileOff, length uint64) (string, bool) {
	if length == 0 || fileOff > ^uint64(0)-length {
		return "invalid range", true
	}
	end := fileOff + length
	for _, r := range info.ForbiddenRegions {
		if r.Size == 0 || r.FileOff > ^uint64(0)-r.Size {
			continue
		}
		if fileOff < r.FileOff+r.Size && end > r.FileOff {
			return r.Name, true
		}
	}
	return "", false
}

// ValidateRelocationRange enforces fail-closed checks before relocating data to [fileOff, fileOff+length).
func (info *BinaryInfo) ValidateRelocationRange(fileOff, length uint64) error {
	if info == nil {
		return errors.New("missing binary info")
	}
	if name, blocked := info.overlapsForbidden(fileOff, length); blocked {
		return fmt.Errorf("unsafe relocation: offset 0x%x overlaps forbidden region %s", fileOff, name)
	}
	seg, ok := info.FindSegment(fileOff, length)
	if !ok {
		return fmt.Errorf("unsafe relocation: offset 0x%x is outside segment file bounds", fileOff)
	}
	if seg.Writable {
		return fmt.Errorf("unsafe relocation: offset 0x%x is inside writable segment %q", fileOff, seg.Name)
	}
	if seg.Name == "__LINKEDIT" {
		return fmt.Errorf("unsafe relocation: offset 0x%x is inside __LINKEDIT", fileOff)
	}
	if !info.IsInRodata(fileOff, length) {
		return fmt.Errorf("unsafe relocation: offset 0x%x is outside whitelisted read-only data sections", fileOff)
	}
	return nil
}

// ValidateInPlaceRange verifies an in-place modification targets non-writable, non-forbidden data.
func (info *BinaryInfo) ValidateInPlaceRange(fileOff, length uint64) error {
	if info == nil {
		return errors.New("missing binary info")
	}
	if name, blocked := info.overlapsForbidden(fileOff, length); blocked {
		return fmt.Errorf("unsafe in-place patch: offset 0x%x overlaps forbidden region %s", fileOff, name)
	}
	seg, ok := info.FindSegment(fileOff, length)
	if !ok {
		return fmt.Errorf("unsafe in-place patch: offset 0x%x is outside segment file bounds", fileOff)
	}
	if seg.Writable {
		return fmt.Errorf("unsafe in-place patch: offset 0x%x is inside writable segment %q", fileOff, seg.Name)
	}
	if seg.Name == "__LINKEDIT" {
		return fmt.Errorf("unsafe in-place patch: offset 0x%x is inside __LINKEDIT", fileOff)
	}
	return nil
}
