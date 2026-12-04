package patcher

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"

	"agy-wrapper/src/parser"
)

type StringReplacement struct {
	Name string
	Old  string
	New  string
}

var StringReplacements = []StringReplacement{
	{
		Name: "disable-play-logging",
		Old:  "https://play.googleapis.com/log",
		New:  "http://0.0.0.0/logging-disabled",
	},
}

// ReplaceStringInPlace replaces all occurrences of oldStr with equal-length newStr.
func ReplaceStringInPlace(buf []byte, oldStr, newStr string, dryRun bool) (int, string, error) {
	return replaceStringInPlace(buf, nil, oldStr, newStr, dryRun)
}

func replaceStringInPlace(buf []byte, info *parser.BinaryInfo, oldStr, newStr string, dryRun bool) (int, string, error) {
	if len(oldStr) != len(newStr) {
		return 0, "", fmt.Errorf("in-place string replacement requires equal lengths: old=%d, new=%d", len(oldStr), len(newStr))
	}

	oldBytes := []byte(oldStr)
	newBytes := []byte(newStr)
	count := 0
	searchPos := 0
	for {
		idx := bytes.Index(buf[searchPos:], oldBytes)
		if idx < 0 {
			break
		}
		absIdx := searchPos + idx
		if info != nil {
			if err := info.ValidateInPlaceRange(uint64(absIdx), uint64(len(newBytes))); err != nil {
				return count, "", err
			}
		}
		if !dryRun {
			copy(buf[absIdx:absIdx+len(newBytes)], newBytes)
		}
		count++
		searchPos = absIdx + len(oldBytes)
	}

	if count == 0 {
		if bytes.Contains(buf, newBytes) {
			return 0, "  Already patched ✓\n", nil
		}
		return 0, "  Target string not found (skipped)\n", nil
	}

	return count, fmt.Sprintf("  Replaced %d occurrence(s) in-place ✓\n", count), nil
}

// FindNullRegion searches strictly inside whitelisted RodataRegions for a zero-byte run >= minSize.
// It never falls back to scanning the full file or writable/metadata/signature regions.
func FindNullRegion(info *parser.BinaryInfo, data []byte, minSize int) (int, int, bool) {
	if info == nil || len(info.RodataRegions) == 0 || minSize <= 0 {
		return 0, 0, false
	}

	probeLen := minSize
	if probeLen > 4096 {
		probeLen = 4096
	}
	probe := make([]byte, probeLen)

	bestStart := -1
	bestEnd := -1
	bestSize := 0

	for _, reg := range info.RodataRegions {
		regStart := int(reg.FileOff)
		regEnd := int(reg.FileOff + reg.Size)
		if regStart < 0 || regStart >= len(data) {
			continue
		}
		if regEnd > len(data) {
			regEnd = len(data)
		}
		if regEnd-regStart < minSize {
			continue
		}

		pos := bytes.Index(data[regStart:regEnd], probe)
		for pos >= 0 {
			absPos := regStart + pos
			start := absPos
			for start > regStart && data[start-1] == 0 {
				start--
			}
			end := absPos + len(probe)
			for end < regEnd && data[end] == 0 {
				end++
			}
			sz := end - start
			if sz >= minSize && sz > bestSize {
				bestStart = start
				bestEnd = end
				bestSize = sz
			}
			if end >= regEnd {
				break
			}
			nextPos := bytes.Index(data[end:regEnd], probe)
			if nextPos < 0 {
				break
			}
			pos = (end - regStart) + nextPos
		}
	}

	if bestStart != -1 {
		return bestStart, bestEnd, true
	}
	return 0, 0, false
}

// selectAlignedRelocationOffset leaves leading zero padding inside [nullStart, nullEnd) when space permits.
func selectAlignedRelocationOffset(nullStart, nullEnd, contentLen int) int {
	aligned := (nullStart + 16 + 15) &^ 15
	if aligned+contentLen+16 <= nullEnd {
		return aligned
	}
	return nullStart
}

// ApplyContent writes newContent in place if it fits, or relocates it strictly into a safe read-only region.
func ApplyContent(buf []byte, info *parser.BinaryInfo, start int, end int, newContent []byte, dryRun bool) (string, error) {
	if info == nil {
		return "", errors.New("missing parsed binary metadata")
	}
	if start < 0 || end < start || end > len(buf) {
		return "", fmt.Errorf("invalid prompt bounds [%d, %d)", start, end)
	}

	oldLen := end - start
	newLen := len(newContent)
	delta := newLen - oldLen

	var logMsg strings.Builder
	logMsg.WriteString(fmt.Sprintf("  Old: %d bytes, New: %d bytes (%+d)\n", oldLen, newLen, delta))

	if err := info.ValidateInPlaceRange(uint64(start), uint64(oldLen)); err != nil {
		return logMsg.String(), err
	}

	if delta <= 0 {
		if !dryRun {
			copy(buf[start:], newContent)
			for i := start + newLen; i < end; i++ {
				buf[i] = ' '
			}
		}
		logMsg.WriteString("  In-place ✓\n")
		return logMsg.String(), nil
	}

	logMsg.WriteString(fmt.Sprintf("  Content grew by %d bytes, searching for string reference...\n", delta))
	promptVA, ok := info.FileToVA(uint64(start))
	if !ok {
		return logMsg.String(), fmt.Errorf("cannot compute VA for offset 0x%x", start)
	}

	targets, oldRefLen, err := info.FindStringRef(promptVA, uint64(oldLen))
	if err != nil {
		return logMsg.String(), fmt.Errorf("string ref not found (VA=0x%x): %w", promptVA, err)
	}

	logMsg.WriteString(fmt.Sprintf("  String ref found: len=%d\n", oldRefLen))
	for _, t := range targets {
		if t.Offset+8 > uint64(len(buf)) {
			return logMsg.String(), fmt.Errorf("relocation target 0x%x out of file bounds", t.Offset)
		}
		logMsg.WriteString(fmt.Sprintf("    %s at file offset 0x%x\n", t.Kind, t.Offset))
	}

	nullStart, nullEnd, found := FindNullRegion(info, buf, newLen+64)
	if !found {
		return logMsg.String(), errors.New("no safe read-only null region large enough (fallback to writable/unsafe regions disabled)")
	}

	writeOff := selectAlignedRelocationOffset(nullStart, nullEnd, newLen)
	if err := info.ValidateRelocationRange(uint64(writeOff), uint64(newLen)); err != nil {
		return logMsg.String(), err
	}

	newVA, ok := info.FileToVA(uint64(writeOff))
	if !ok {
		return logMsg.String(), errors.New("relocation target not in any loadable segment")
	}

	logMsg.WriteString(fmt.Sprintf("  Relocating to offset 0x%x (VA 0x%x), %d bytes available\n", writeOff, newVA, nullEnd-writeOff))

	if !dryRun {
		copy(buf[writeOff:], newContent)
		for _, t := range targets {
			if strings.Contains(t.Kind, "addend") || strings.Contains(t.Kind, "ptr") {
				binary.LittleEndian.PutUint64(buf[t.Offset:t.Offset+8], newVA)
			} else if strings.Contains(t.Kind, "len") {
				binary.LittleEndian.PutUint64(buf[t.Offset:t.Offset+8], uint64(newLen))
			}
		}
		for i := start; i < end; i++ {
			buf[i] = 0
		}
	}

	logMsg.WriteString(fmt.Sprintf("  Relocated %d bytes ✓\n", newLen))
	return logMsg.String(), nil
}
