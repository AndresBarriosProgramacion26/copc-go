package las

// MinRecordLength returns the size of a point format's records without extra
// bytes, or 0 if the format does not exist.
func MinRecordLength(format uint8) int {
	if format > 10 {
		return 0
	}
	return [...]int{20, 28, 26, 34, 57, 63, 30, 36, 38, 59, 67}[format]
}

// IsExtended reports whether a format is one of the LAS 1.4 formats, 6 to 10,
// whose core is 30 bytes.
func IsExtended(format uint8) bool { return format >= 6 }

// HasGPSTime reports whether a format's records hold a GPS time.
func HasGPSTime(format uint8) bool { return format != 0 && format != 2 && format <= 10 }

// HasRGB reports whether a format's records hold colour.
func HasRGB(format uint8) bool {
	return format == 2 || format == 3 || format == 5 || format == 7 || format == 8 || format == 10
}

// HasNIR reports whether a format's records hold near infrared.
func HasNIR(format uint8) bool { return format == 8 || format == 10 }

// HasWavePacket reports whether a format's records hold a wave packet descriptor.
func HasWavePacket(format uint8) bool {
	return format == 4 || format == 5 || format == 9 || format == 10
}

// WavePacketSize is the size of a wave packet descriptor in a record.
const WavePacketSize = 29

// A Field selects columns of Points, and the compressed layers to decode.
type Field uint32

// The fields of a point.
const (
	// XYZ selects X, Y and Z.
	XYZ Field = 1 << iota
	// Intensity selects Intensity.
	Intensity
	// Returns selects ReturnNumber and NumberOfReturns.
	Returns
	// Flags selects Flags: the classification flags, the scan direction and
	// the edge of flight line.
	Flags
	// Classification selects Classification.
	Classification
	// ScanAngle selects ScanAngle.
	ScanAngle
	// UserData selects UserData.
	UserData
	// PointSourceID selects PointSourceID.
	PointSourceID
	// GPSTime selects GPSTime.
	GPSTime
	// RGB selects Red, Green and Blue.
	RGB
	// NIR selects NIR.
	NIR
	// WavePacket selects the WavePacket columns.
	WavePacket
	// ScannerChannel selects ScannerChannel.
	ScannerChannel
	// ExtraBytes selects Extra.
	ExtraBytes

	// All selects every field a format has.
	All Field = 1<<iota - 1
)

// Available returns the fields a format's records hold, given whether they have
// extra bytes.
func Available(format uint8, extraBytes int) Field {
	f := XYZ | Intensity | Returns | Flags | Classification | ScanAngle | UserData | PointSourceID
	if HasGPSTime(format) {
		f |= GPSTime
	}
	if HasRGB(format) {
		f |= RGB
	}
	if HasNIR(format) {
		f |= NIR
	}
	if HasWavePacket(format) {
		f |= WavePacket
	}
	if IsExtended(format) {
		f |= ScannerChannel
	}
	if extraBytes > 0 {
		f |= ExtraBytes
	}
	return f
}

// ColumnBytes returns the memory one point takes in Points with these fields.
func ColumnBytes(format uint8, extraBytes int, fields Field) int {
	f := fields & Available(format, extraBytes)
	n := 0
	for _, c := range []struct {
		field Field
		size  int
	}{
		{XYZ, 12}, {Intensity, 2}, {Returns, 2}, {Flags, 1}, {Classification, 1}, {ScanAngle, 2},
		{UserData, 1}, {PointSourceID, 2}, {GPSTime, 8}, {RGB, 6}, {NIR, 2}, {ScannerChannel, 1},
		{WavePacket, 29}, {ExtraBytes, extraBytes},
	} {
		if f&c.field != 0 {
			n += c.size
		}
	}
	return n
}
