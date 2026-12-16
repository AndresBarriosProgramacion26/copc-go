package las

import (
	"encoding/binary"
	"fmt"
)

// Sizes of a VLR's and an EVLR's header.
const (
	VLRHeaderSize  = 54
	EVLRHeaderSize = 60
)

// VLR is a variable-length record, or an extended one in EVLRs. The two differ
// only in the width of their length on disk.
type VLR struct {
	Reserved    uint16
	UserID      string
	RecordID    uint16
	Description string
	Data        []byte
}

// Is reports whether the record has this user ID and record ID.
func (v *VLR) Is(userID string, recordID uint16) bool {
	return v.UserID == userID && v.RecordID == recordID
}

// ParseVLRs parses up to count records from data, which must start at the first
// and end where the records must end. It returns the records and the bytes they
// take. Like LASzip it is lenient about what other writers get wrong: it stops when
// no header fits, whatever count says, and cuts short a record that claims more
// data than remains.
func ParseVLRs(data []byte, count int) ([]VLR, int) {
	return parseRecords(data, count, false)
}

// ParseEVLRs parses extended records as ParseVLRs does records.
func ParseEVLRs(data []byte, count int) ([]VLR, int) {
	return parseRecords(data, count, true)
}

func parseRecords(data []byte, count int, extended bool) ([]VLR, int) {
	headerSize := VLRHeaderSize
	if extended {
		headerSize = EVLRHeaderSize
	}
	count = max(min(count, len(data)/headerSize), 0)
	vlrs := make([]VLR, 0, count)
	pos := 0
	for range count {
		if len(data)-pos < headerSize {
			break
		}
		h := data[pos:]
		v := VLR{
			Reserved: binary.LittleEndian.Uint16(h),
			UserID:   cString(h[2:18]),
			RecordID: binary.LittleEndian.Uint16(h[18:]),
		}
		var length uint64
		if extended {
			length = binary.LittleEndian.Uint64(h[20:])
			v.Description = cString(h[28:60])
		} else {
			length = uint64(binary.LittleEndian.Uint16(h[20:]))
			v.Description = cString(h[22:54])
		}
		pos += headerSize
		end := pos + int(min(length, uint64(len(data)-pos)))
		v.Data = data[pos:end:end]
		pos = end
		vlrs = append(vlrs, v)
	}
	return vlrs, pos
}

// AppendVLR appends a record's bytes to dst.
func AppendVLR(dst []byte, v VLR) ([]byte, error) {
	if len(v.Data) > 65535 {
		return nil, fmt.Errorf("las: VLR %q, %d of %d bytes: only an EVLR holds more than 65535", v.UserID, v.RecordID, len(v.Data))
	}
	h := make([]byte, VLRHeaderSize)
	binary.LittleEndian.PutUint16(h, v.Reserved)
	copy(h[2:18], v.UserID)
	binary.LittleEndian.PutUint16(h[18:], v.RecordID)
	binary.LittleEndian.PutUint16(h[20:], uint16(len(v.Data)))
	copy(h[22:54], v.Description)
	return append(append(dst, h...), v.Data...), nil
}

// AppendEVLR appends an extended record's bytes to dst.
func AppendEVLR(dst []byte, v VLR) []byte {
	h := make([]byte, EVLRHeaderSize)
	binary.LittleEndian.PutUint16(h, v.Reserved)
	copy(h[2:18], v.UserID)
	binary.LittleEndian.PutUint16(h[18:], v.RecordID)
	binary.LittleEndian.PutUint64(h[20:], uint64(len(v.Data)))
	copy(h[28:60], v.Description)
	return append(append(dst, h...), v.Data...)
}
