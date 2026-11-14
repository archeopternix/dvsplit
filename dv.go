package main

import (
	"fmt"
	"io"
)

type dvProfile struct {
	system    string
	width     uint32
	height    uint32
	rate      uint32
	scale     uint32
	frameSize uint32
}

func dvHeaderProfile(header []byte, size uint32) (dvProfile, error) {
	// DSF in the DIF header identifies the television system independently of size.
	if header[0]&0xe0 != 0 || header[1]>>4 != 0 || header[2] != 0 {
		return dvProfile{}, fmt.Errorf("invalid first DIF header")
	}
	p := dvProfile{"NTSC", 720, 480, 30000, 1001, 120000}
	if header[3]&0x80 != 0 {
		p = dvProfile{"PAL", 720, 576, 25, 1, 144000}
	}
	if size != p.frameSize {
		return dvProfile{}, fmt.Errorf("%s DV25 frame requires %d bytes, got %d", p.system, p.frameSize, size)
	}
	return p, nil
}

func readDVProfile(r io.ReaderAt, offset int64, size uint32) (dvProfile, error) {
	var header [4]byte
	if size < uint32(len(header)) {
		return dvProfile{}, fmt.Errorf("incomplete DV frame (%d bytes)", size)
	}
	if _, err := r.ReadAt(header[:], offset); err != nil {
		return dvProfile{}, fmt.Errorf("read DIF header: %w", err)
	}
	p, err := dvHeaderProfile(header[:], size)
	if err != nil {
		return dvProfile{}, err
	}
	// Only VAUX pack slots are examined, never arbitrary compressed payload bytes.
	// If the first sequence has no source pack, try the remaining sequences.
	var vaux [3 * 80]byte
	for sequence := 0; sequence < int(size)/(150*80); sequence++ {
		if _, err := r.ReadAt(vaux[:], offset+int64(sequence*150*80+3*80)); err != nil {
			return dvProfile{}, fmt.Errorf("read DV VAUX: %w", err)
		}
		found := false
		for block := 0; block < 3; block++ {
			b := vaux[block*80 : (block+1)*80]
			if b[0]>>5 != 2 || b[1]>>4 != byte(sequence) || b[2] != byte(block) {
				return dvProfile{}, fmt.Errorf("invalid VAUX DIF block %d", block)
			}
			for pos := 3; pos+5 <= len(b); pos += 5 {
				pack := b[pos : pos+5]
				if pack[0] != 0x60 {
					continue
				}
				if pack[3]&0x1f != 0 || (pack[3]&0x20 != 0) != (header[3]&0x80 != 0) {
					return dvProfile{}, fmt.Errorf("unsupported or inconsistent DV VAUX source profile")
				}
				found = true
			}
		}
		if found {
			return p, nil
		}
	}
	return dvProfile{}, fmt.Errorf("cannot establish DV25 profile: VAUX source pack missing")
}
