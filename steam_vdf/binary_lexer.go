package steam_vdf

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"unicode/utf16"
)

type binaryLexItem struct {
	typ     BinaryType
	val     any
	unknown bool // record whose type byte is not a known pack type
}

type binaryLexStateFn func(*binaryLexer) binaryLexStateFn

// binaryLexer decodes the binary VDF record stream. Every record is a
// type byte followed by a NUL-terminated key and a type-specific payload;
// nested subtrees are records of BinaryTypeNone whose children follow,
// terminated by a BinaryTypeNullMarker byte.
type binaryLexer struct {
	r      *bytes.Reader
	eof    bool
	expTyp BinaryType
	items  chan binaryLexItem
}

func newBinaryLexer(data []byte) *binaryLexer {
	l := &binaryLexer{
		r:     bytes.NewReader(data),
		items: make(chan binaryLexItem),
	}
	go l.run()
	return l
}

func (bl *binaryLexer) run() {
	for st := lexBinaryType; st != nil; {
		st = st(bl)
	}
	close(bl.items)
}

// lexBinaryType reads the record's type byte. Valve's KVPacker::ReadAsBinary
// has no explicit unknown-type handling: its default branch reads the key,
// sets no value, and lets the following byte act as the peer/nullmarker —
// so unknown bytes are records like any other, not errors. They are
// carried with the unknown flag because raw bytes 0xFF/0xFE share values
// with the stream-end/error sentinels.
func lexBinaryType(bl *binaryLexer) binaryLexStateFn {
	t, err := bl.readByte()
	if err != nil {
		return bl.errorf(err)
	}

	bit := BinaryType(t)

	if !IsKnownBinaryType(bit) {
		bl.items <- binaryLexItem{bit, nil, true}
		return lexBinaryUnknownKey
	}

	if bit == BinaryTypeNullMarker {
		// subtree terminator; at the root it closes the root list, which
		// the parser treats as the end of the load
		bl.emit(BinaryTypeNullMarker, nil)
		return lexBinaryType
	}

	bl.expTyp = bit
	bl.emit(bit, nil)

	return lexBinaryKey
}

// lexBinaryUnknownKey reads the key of an unknown-type record. No payload
// follows; the next byte is the peer/nullmarker type.
func lexBinaryUnknownKey(bl *binaryLexer) binaryLexStateFn {
	str, err := bl.readString()
	if err != nil {
		return bl.errorf(err)
	}

	bl.emit(BinaryTypeString, str)

	return lexBinaryType
}

func lexBinaryKey(bl *binaryLexer) binaryLexStateFn {
	// the key is always a NUL-terminated string, whatever payload type
	// follows it
	str, err := bl.readString()
	if err != nil {
		return bl.errorf(err)
	}

	bl.emit(BinaryTypeString, str)

	return lexBinaryValue
}

// lexBinaryValue reads the payload for the pending record type. None and
// NullMarker records carry no payload; they only open or close subtrees.
func lexBinaryValue(bl *binaryLexer) binaryLexStateFn {

	var val any
	var err error

	switch bl.expTyp {
	case BinaryTypeNullMarker:
		// do nothing
	case BinaryTypeNone:
		// do nothing
	case BinaryTypeColor:
		fallthrough
	case BinaryTypeInt:
		val, err = bl.readInt()
	case BinaryTypePtr:
		// CUtlBuffer PutPtr/GetPtr write sizeof(void*) bytes
		// Steam client is 64-bit on every platform it ships for, so 8.
		val, err = bl.readPtr()
	case BinaryTypeString:
		val, err = bl.readString()
	case BinaryTypeUint64:
		val, err = bl.readUint64()
	case BinaryTypeFloat:
		val, err = bl.readFloat32()
	case BinaryTypeWString:
		val, err = bl.readWString()
	default:
		err = errors.New("unsupported vdf binary item type")
	}

	if err == nil {
		bl.emit(bl.expTyp, val)
	} else {
		bl.errorf(err)
		return nil
	}

	bl.expTyp = BinaryTypeNone

	return lexBinaryType
}

// readString reads a NUL-terminated string with no length prefix. The
// terminator is byte 0, which is also the BinaryTypeNone record type, so
// a stray zero byte ends the string rather than erroring.
func (bl *binaryLexer) readString() (string, error) {
	var bts []byte
	for {
		var b byte
		if err := binary.Read(bl.r, binary.LittleEndian, &b); err == nil {
			if b == byte(BinaryTypeNone) {
				break
			}
			bts = append(bts, b)
		} else {
			return "", err
		}
	}
	return string(bts), nil
}

// readWString returns the decoded string, or nil (no error) when the
// value is skipped: KVPacker::ReadAsBinary trusts the uint16 code-unit
// count only while the body fits the remaining buffer (the
// GetBytesRemaining guard) — otherwise no value is set and the node
// keeps just its name. An empty wstring is a zero count.
func (bl *binaryLexer) readWString() (any, error) {
	var nLength uint16
	if err := binary.Read(bl.r, binary.LittleEndian, &nLength); err != nil {
		return nil, err
	}
	if nLength == 0 {
		return "", nil
	}
	if int(nLength)*2 > bl.r.Len() {
		return nil, nil
	}
	ws := make([]uint16, nLength)
	if err := binary.Read(bl.r, binary.LittleEndian, ws); err != nil {
		return nil, err
	}
	return string(utf16.Decode(ws)), nil
}

func (bl *binaryLexer) readByte() (b byte, err error) {
	err = binary.Read(bl.r, binary.LittleEndian, &b)
	return b, err
}

func (bl *binaryLexer) readInt() (i uint32, err error) {
	err = binary.Read(bl.r, binary.LittleEndian, &i)
	return i, err
}

// readPtr reads sizeof(void*) bytes; 64-bit Steam builds store 8.
func (bl *binaryLexer) readPtr() (p uint64, err error) {
	err = binary.Read(bl.r, binary.LittleEndian, &p)
	return p, err
}

func (bl *binaryLexer) readUint64() (ui64 uint64, err error) {
	err = binary.Read(bl.r, binary.LittleEndian, &ui64)
	return ui64, err
}

func (bl *binaryLexer) readFloat32() (f32 float32, err error) {
	err = binary.Read(bl.r, binary.LittleEndian, &f32)
	return f32, err
}

// errorf maps a read failure to a sentinel: io.EOF becomes BinaryTypeEOF
// so the parser can tell a clean end of stream from a record truncated
// mid-way (unexpected EOF or a short read is a real error).
func (bl *binaryLexer) errorf(err error) binaryLexStateFn {

	if errors.Is(err, io.EOF) {
		bl.emit(BinaryTypeEOF, nil)
		return nil
	}

	bl.items <- binaryLexItem{BinaryTypeError, err, false}
	return nil
}

func (bl *binaryLexer) emit(t BinaryType, val any) {
	bl.items <- binaryLexItem{t, val, false}
}

func (bl *binaryLexer) nextItem() binaryLexItem {
	for {
		select {
		case item := <-bl.items:
			return item
		}
	}
}
