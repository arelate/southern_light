package steam_vdf

import (
	"errors"
	"io"
)

type binaryParseStateFn func(parser *binaryParser) binaryParseStateFn

// binaryParser assembles lexer records into the tree. A BinaryTypeNone
// record opens a subtree: the node is pushed onto the stack and its
// children follow until the matching NullMarker. Typed records attach to
// the enclosing subtree, or to the root list when the stack is empty,
// exactly as KVPacker::ReadAsBinary assembles nodes.
type binaryParser struct {
	lex   *binaryLexer
	stack ValveDataFile
	kv    ValveDataFile
	err   error
}

func newBinaryParser(lex *binaryLexer) *binaryParser {
	p := &binaryParser{
		lex: lex,
		kv:  make(ValveDataFile, 0),
	}
	return p
}

func (bp *binaryParser) run() error {
	for st := parseNextValue; st != nil; {
		st = st(bp)
	}
	if bp.err != nil {
		return bp.err
	}
	return nil
}

// attach places a finished record under the enclosing subtree, or at the
// root list when the stack is empty.
func (bp *binaryParser) attach(item *KeyValues) {
	if len(bp.stack) == 0 {
		bp.kv = append(bp.kv, item)
	} else {
		bp.stack[len(bp.stack)-1].Values = append(bp.stack[len(bp.stack)-1].Values, item)
	}
}

func parseNextValue(bp *binaryParser) binaryParseStateFn {

	// atListStart tracks whether the next type read is the first record
	// of the current list — the root list at entry, a list just opened
	// by a None record after a push. It only shapes the EOF error: every
	// list must be closed by a NullMarker (KVPacker::ReadAsBinary
	// returns buffer.IsValid()), so EOF where a record type or that
	// marker is expected fails the load either way.
	atListStart := true

	for {
		itemType := bp.lex.nextItem()

		if itemType.typ == BinaryTypeError {
			bp.err = itemType.val.(error)
			return nil
		}

		if itemType.typ == BinaryTypeEOF {
			if atListStart {
				bp.err = errors.New("unexpected vdf binary EOF at list start")
			} else {
				bp.err = errors.New("unexpected vdf binary EOF while parsing peer/nullmarker")
			}
			return nil
		}

		// NullMarker closes the innermost subtree. At the root it closes
		// the root list: the load is complete and anything after it is
		// never read (ReadAsBinary breaks out of its peer loop).
		if itemType.typ == BinaryTypeNullMarker {
			if len(bp.stack) > 0 {
				bp.stack = bp.stack[:len(bp.stack)-1]
				atListStart = false // the enclosing list continues
				continue
			}
			return nil
		}

		// the key is read whatever the payload type is
		itemKey := bp.lex.nextItem()

		if itemKey.typ == BinaryTypeEOF {
			bp.err = errors.New("unexpected vdf binary EOF while parsing key")
			return nil
		}

		if itemKey.typ == BinaryTypeError {
			bp.err = itemKey.val.(error)
			return nil
		}

		if itemKey.typ != BinaryTypeString {
			bp.err = errors.New("vdf binary key must be string")
			return nil
		}

		if itemType.unknown {
			// unknown record type: ReadAsBinary's default branch reads
			// the key, sets no value, and lets the next byte act as the
			// peer/nullmarker — the node keeps just its name and the
			// default (none) type
			bp.attach(&KeyValues{Key: itemKey.val.(string)})
			atListStart = false
			continue
		}

		itemVal := bp.lex.nextItem()

		if itemVal.typ == BinaryTypeEOF {
			bp.err = errors.New("unexpected vdf binary EOF while parsing value")
			return nil
		}

		if itemVal.typ == BinaryTypeError {
			bp.err = itemVal.val.(error)
			return nil
		}

		if itemType.typ == BinaryTypeWString && itemVal.val == nil {
			// a WSTRING count whose body does not fit the remaining
			// buffer is skipped silently (the GetBytesRemaining guard);
			// the node keeps just its name and the default (none) type
			bp.attach(&KeyValues{Key: itemKey.val.(string)})
			atListStart = false
			continue
		}

		item := &KeyValues{
			Key:        itemKey.val.(string),
			Type:       itemType.typ,
			TypedValue: itemVal.val,
		}
		// containers keep TypedValue nil; only leaf records carry one

		bp.attach(item)
		if itemType.typ == BinaryTypeNone {
			bp.stack = append(bp.stack, item)
			atListStart = true // its children open a fresh list
			continue
		}
		atListStart = false
	}
}

func ReadBinary(reader io.Reader) (ValveDataFile, error) {

	// the whole stream is buffered so GetBytesRemaining-style guards can
	// be evaluated — KVPacker::ReadAsBinary runs over a fully-sized
	// CUtlBuffer, and the WSTRING guard depends on the bytes remaining
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}

	p := newBinaryParser(newBinaryLexer(data))
	if err := p.run(); err != nil {
		return nil, p.err
	}

	return p.kv, nil
}
