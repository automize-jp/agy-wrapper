package parser

import (
	"bytes"
	"encoding/binary"
	"errors"
)

const (
	peSecCntUninitData = 0x00000080
	peSecMemDiscard    = 0x02000000
	peSecMemExecute    = 0x20000000
	peSecMemRead       = 0x40000000
	peSecMemWrite      = 0x80000000
)

func isSafePERodataSection(name string, characteristics uint32) bool {
	if (characteristics&peSecMemRead) == 0 ||
		(characteristics&peSecMemWrite) != 0 ||
		(characteristics&peSecMemExecute) != 0 ||
		(characteristics&peSecMemDiscard) != 0 ||
		(characteristics&peSecCntUninitData) != 0 {
		return false
	}
	return name == ".rdata" || name == ".rodata"
}

func (info *BinaryInfo) parsePE(peOff uint32) {
	d := info.Data
	coffOff := peOff + 4
	if int(coffOff+20) > len(d) {
		info.Format = ""
		return
	}
	numSections := binary.LittleEndian.Uint16(d[coffOff+2 : coffOff+4])
	optHdrSize := binary.LittleEndian.Uint16(d[coffOff+16 : coffOff+18])

	optOff := coffOff + 20
	if int(optOff+32) > len(d) {
		info.Format = ""
		return
	}
	optMagic := binary.LittleEndian.Uint16(d[optOff : optOff+2])

	if optMagic == 0x20b { // PE32+ (64-bit)
		info.ImageBase = binary.LittleEndian.Uint64(d[optOff+24 : optOff+32])
	} else if optMagic == 0x10b { // PE32 (32-bit)
		info.ImageBase = uint64(binary.LittleEndian.Uint32(d[optOff+28 : optOff+32]))
	} else {
		info.Format = ""
		return
	}

	sectionOff := optOff + uint32(optHdrSize)
	for i := 0; i < int(numSections); i++ {
		off := sectionOff + uint32(i*40)
		if int(off+40) > len(d) {
			break
		}
		rawName := d[off : off+8]
		name := string(bytes.TrimRight(rawName, "\x00"))
		virtualAddress := binary.LittleEndian.Uint32(d[off+12 : off+16])
		rawSize := binary.LittleEndian.Uint32(d[off+16 : off+20])
		rawOffset := binary.LittleEndian.Uint32(d[off+20 : off+24])
		characteristics := binary.LittleEndian.Uint32(d[off+36 : off+40])

		if rawSize == 0 {
			continue
		}

		vaddr := info.ImageBase + uint64(virtualAddress)
		writable := (characteristics & peSecMemWrite) != 0
		executable := (characteristics & peSecMemExecute) != 0

		info.Segments = append(info.Segments, Segment{
			Name:       name,
			FileOff:    uint64(rawOffset),
			VAddr:      vaddr,
			Size:       uint64(rawSize),
			Writable:   writable,
			Executable: executable,
		})
		info.PESections = append(info.PESections, PESection{
			FileOff:         uint64(rawOffset),
			VAddr:           vaddr,
			Size:            uint64(rawSize),
			Name:            name,
			Characteristics: characteristics,
		})
		if info.SegmentFlags == nil {
			info.SegmentFlags = make(map[uint64]uint32)
		}
		info.SegmentFlags[uint64(rawOffset)] = characteristics

		if executable || (characteristics&peSecMemDiscard) != 0 {
			info.ForbiddenRegions = append(info.ForbiddenRegions, FileRange{
				Name:    name,
				FileOff: uint64(rawOffset),
				Size:    uint64(rawSize),
			})
			continue
		}

		if isSafePERodataSection(name, characteristics) && rawSize >= 128 {
			info.RodataRegions = append(info.RodataRegions, RodataRegion{
				Name:    name,
				FileOff: uint64(rawOffset),
				Size:    uint64(rawSize),
				VAddr:   vaddr,
			})
		}
	}
}

func (info *BinaryInfo) findRefPE(promptVA uint64, expectedLen uint64) ([]PatchTarget, uint64, error) {
	vaBytes := make([]byte, 8)
	binary.LittleEndian.PutUint64(vaBytes, promptVA)
	d := info.Data

	for _, sec := range info.PESections {
		if sec.Characteristics&peSecMemExecute != 0 {
			continue
		}
		segStart := int(sec.FileOff)
		segEnd := int(sec.FileOff + sec.Size)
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
	return nil, 0, errors.New("string reference not found in PE sections")
}
