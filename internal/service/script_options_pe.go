package service

import (
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	peResourceRCDATA          = 10
	peScriptOptionsResourceID = 112
)

// extractEmbeddedScriptOptionsManifest reads only the dedicated RCDATA
// resource from the uploaded PE image. No uploaded code is executed and no
// loose sidecar is required. A historical executable without the resource is
// a valid legacy release (found=false, err=nil).
func extractEmbeddedScriptOptionsManifest(data []byte) ([]byte, bool, error) {
	peOffset, err := peHeaderOffset(data)
	if err != nil {
		return nil, false, nil // Historical tests and non-PE fixtures stay legacy.
	}
	coff := peOffset + 4
	if !rangeOK(data, coff, 20) || string(data[peOffset:peOffset+4]) != "PE\x00\x00" {
		return nil, false, nil
	}
	sectionCount := int(binary.LittleEndian.Uint16(data[coff+2 : coff+4]))
	optionalSize := int(binary.LittleEndian.Uint16(data[coff+16 : coff+18]))
	optional := coff + 20
	if sectionCount <= 0 || optionalSize < 96 || !rangeOK(data, optional, optionalSize) {
		return nil, false, errors.New("PE optional header is truncated")
	}
	dataDirectory := optional + 96
	if binary.LittleEndian.Uint16(data[optional:optional+2]) == 0x20b {
		dataDirectory = optional + 112
		if optionalSize < 120 {
			return nil, false, errors.New("PE32+ optional header is truncated")
		}
	}
	if !rangeOK(data, dataDirectory+16, 8) {
		return nil, false, errors.New("PE resource data directory is missing")
	}
	resourceRVA := binary.LittleEndian.Uint32(data[dataDirectory+16 : dataDirectory+20])
	if resourceRVA == 0 {
		return nil, false, nil
	}
	sectionTable := optional + optionalSize
	if !rangeOK(data, sectionTable, sectionCount*40) {
		return nil, false, errors.New("PE section table is truncated")
	}
	rvaToOffset := func(rva uint32) (int, bool) {
		for index := 0; index < sectionCount; index++ {
			section := sectionTable + index*40
			virtualSize := binary.LittleEndian.Uint32(data[section+8 : section+12])
			virtualAddress := binary.LittleEndian.Uint32(data[section+12 : section+16])
			rawSize := binary.LittleEndian.Uint32(data[section+16 : section+20])
			rawPointer := binary.LittleEndian.Uint32(data[section+20 : section+24])
			span := virtualSize
			if rawSize > span {
				span = rawSize
			}
			if rva < virtualAddress || rva >= virtualAddress+span {
				continue
			}
			offset := uint64(rawPointer) + uint64(rva-virtualAddress)
			if offset >= uint64(len(data)) {
				return 0, false
			}
			return int(offset), true
		}
		return 0, false
	}
	resourceBase, ok := rvaToOffset(resourceRVA)
	if !ok || !rangeOK(data, resourceBase, 16) {
		return nil, false, errors.New("PE resource directory is outside the image")
	}
	type directoryEntry struct {
		id         uint32
		named      bool
		child      bool
		relativeTo int
	}
	readEntries := func(directory int) ([]directoryEntry, error) {
		if !rangeOK(data, directory, 16) {
			return nil, errors.New("PE resource directory header is truncated")
		}
		named := int(binary.LittleEndian.Uint16(data[directory+12 : directory+14]))
		ids := int(binary.LittleEndian.Uint16(data[directory+14 : directory+16]))
		count := named + ids
		if count < 0 || count > (1<<20) || !rangeOK(data, directory+16, count*8) {
			return nil, errors.New("PE resource directory entries are truncated")
		}
		entries := make([]directoryEntry, 0, count)
		for index := 0; index < count; index++ {
			at := directory + 16 + index*8
			nameOrID := binary.LittleEndian.Uint32(data[at : at+4])
			offset := binary.LittleEndian.Uint32(data[at+4 : at+8])
			entry := directoryEntry{id: nameOrID & 0x7fffffff, named: nameOrID&0x80000000 != 0, child: offset&0x80000000 != 0}
			if entry.child {
				entry.relativeTo = resourceBase + int(offset&0x7fffffff)
			} else {
				entry.relativeTo = resourceBase + int(offset)
			}
			entries = append(entries, entry)
		}
		return entries, nil
	}
	root, err := readEntries(resourceBase)
	if err != nil {
		return nil, false, err
	}
	var typeDirectory int
	foundType := false
	for _, entry := range root {
		if !entry.named && entry.id == peResourceRCDATA && entry.child {
			typeDirectory, foundType = entry.relativeTo, true
			break
		}
	}
	if !foundType {
		return nil, false, nil
	}
	names, err := readEntries(typeDirectory)
	if err != nil {
		return nil, false, err
	}
	var nameEntry directoryEntry
	foundName := false
	for _, entry := range names {
		if !entry.named && entry.id == peScriptOptionsResourceID {
			nameEntry, foundName = entry, true
			break
		}
	}
	if !foundName {
		return nil, false, nil
	}
	dataEntryOffset := nameEntry.relativeTo
	if nameEntry.child {
		languages, err := readEntries(nameEntry.relativeTo)
		if err != nil {
			return nil, false, err
		}
		foundLanguage := false
		for _, entry := range languages {
			if !entry.child {
				dataEntryOffset, foundLanguage = entry.relativeTo, true
				break
			}
		}
		if !foundLanguage {
			return nil, false, nil
		}
	}
	if !rangeOK(data, dataEntryOffset, 16) {
		return nil, false, errors.New("PE resource data entry is truncated")
	}
	rva := binary.LittleEndian.Uint32(data[dataEntryOffset : dataEntryOffset+4])
	size := binary.LittleEndian.Uint32(data[dataEntryOffset+4 : dataEntryOffset+8])
	if size == 0 || size > scriptReleaseManifestMaxBytes {
		return nil, false, fmt.Errorf("%w：内嵌清单大小无效", ErrScriptManifestInvalid)
	}
	offset, ok := rvaToOffset(rva)
	if !ok || !rangeOK(data, offset, int(size)) {
		return nil, false, errors.New("PE resource payload is outside the image")
	}
	return append([]byte(nil), data[offset:offset+int(size)]...), true, nil
}

func peHeaderOffset(data []byte) (int, error) {
	if len(data) < 0x40 || data[0] != 'M' || data[1] != 'Z' {
		return 0, errors.New("not a PE image")
	}
	offset := uint64(binary.LittleEndian.Uint32(data[0x3c:0x40]))
	if offset < 0x40 || offset+24 > uint64(len(data)) {
		return 0, errors.New("PE header offset is invalid")
	}
	return int(offset), nil
}

func rangeOK(data []byte, offset, size int) bool {
	return offset >= 0 && size >= 0 && offset <= len(data) && size <= len(data)-offset
}
