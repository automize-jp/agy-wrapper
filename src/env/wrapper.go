package env

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
)

// WrapperMarker identifies agy-wrapper binaries.
const WrapperMarker = "AGY_WRAPPER_SIGNATURE_MARKER_V1"

const (
	legacyWrapperMarker = "agy-wrapper/src/"
	maxWrapperScanSize  = 32 * 1024 * 1024
	magicHeaderReadSize = 4096
)

// IsWrapperBytes reports whether buf contains agy-wrapper build signatures.
func IsWrapperBytes(buf []byte) bool {
	return bytes.Contains(buf, []byte(WrapperMarker)) ||
		bytes.Contains(buf, []byte(legacyWrapperMarker))
}

// HasNativeMagicBytes reports whether header starts with a supported ELF, Mach-O (thin or fat), or PE signature.
func HasNativeMagicBytes(header []byte) bool {
	if len(header) < 4 {
		return false
	}
	if bytes.Equal(header[:4], []byte("\x7fELF")) ||
		bytes.Equal(header[:4], []byte("\xcf\xfa\xed\xfe")) ||
		bytes.Equal(header[:4], []byte("\xce\xfa\xed\xfe")) {
		return true
	}
	if len(header) >= 8 {
		fatMagic := binary.BigEndian.Uint32(header[:4])
		nfatArch := binary.BigEndian.Uint32(header[4:8])
		if (fatMagic == 0xcafebabe || fatMagic == 0xcafebabf) && nfatArch >= 1 && nfatArch <= 16 {
			return true
		}
	}
	if len(header) > 0x40 && bytes.Equal(header[:2], []byte("MZ")) {
		peOff := binary.LittleEndian.Uint32(header[0x3C : 0x3C+4])
		if uint64(peOff)+4 <= uint64(len(header)) && bytes.Equal(header[peOff:peOff+4], []byte("PE\x00\x00")) {
			return true
		}
	}
	return false
}

func isNativeBinaryFile(candidatePath string, size int64) bool {
	f, err := os.Open(candidatePath)
	if err != nil {
		return false
	}
	defer f.Close()

	header := make([]byte, magicHeaderReadSize)
	n, err := io.ReadFull(f, header)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return false
	}
	header = header[:n]

	if !hasNativeMagicWithPEFallback(f, header, size) {
		return false
	}

	// Only scan files below maxWrapperScanSize for wrapper signatures to keep startup ~0ms on 200MB+ upstream binaries.
	if size < maxWrapperScanSize {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return false
		}
		data, err := io.ReadAll(f)
		if err != nil {
			return false
		}
		if IsWrapperBytes(data) {
			return false
		}
	}

	return true
}

func hasNativeMagicWithPEFallback(f *os.File, header []byte, size int64) bool {
	if HasNativeMagicBytes(header) {
		return true
	}
	if len(header) <= 0x40 || !bytes.Equal(header[:2], []byte("MZ")) {
		return false
	}
	peOff := int64(binary.LittleEndian.Uint32(header[0x3C : 0x3C+4]))
	if peOff < 0 || peOff+4 > size || peOff > 1024*1024 {
		return false
	}
	var sig [4]byte
	if _, err := f.ReadAt(sig[:], peOff); err != nil {
		return false
	}
	return bytes.Equal(sig[:], []byte("PE\x00\x00"))
}

// IsCandidateWrapper returns true if candidate is a wrapper, script, or non-native binary.
func IsCandidateWrapper(candidatePath string) bool {
	fi, err := os.Stat(candidatePath)
	if err != nil || fi.IsDir() {
		return true
	}
	return !isNativeBinaryFile(candidatePath, fi.Size())
}
