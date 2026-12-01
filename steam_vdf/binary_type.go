package steam_vdf

// BinaryType is the record type byte leading every binary VDF item,
// matching the PACK_* constants in Valve's kvpacker.h. BinaryTypeNone
// marks a subtree container, and its byte value (0) doubles as the NUL
// string terminator. BinaryTypeNullMarker closes a subtree and terminates
// the file. Error/EOF are internal lexer sentinels and never appear on
// disk.
type BinaryType byte

// https://github.com/ValveSoftware/source-sdk-2013/blob/master/sp/src/public/tier1/kvpacker.h
const (
	BinaryTypeNone BinaryType = iota
	BinaryTypeString
	BinaryTypeInt
	BinaryTypeFloat
	BinaryTypePtr
	BinaryTypeWString
	BinaryTypeColor
	BinaryTypeUint64
	BinaryTypeNullMarker
	BinaryTypeError BinaryType = 254
	BinaryTypeEOF   BinaryType = 255
)

func IsKnownBinaryType(b BinaryType) bool {
	return b <= BinaryTypeNullMarker
}
