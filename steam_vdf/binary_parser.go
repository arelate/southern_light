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

func parseNextValue(bp *binaryParser) binaryParseStateFn {

	for {
		itemType := bp.lex.nextItem()

		if itemType.typ == BinaryTypeError {
			bp.err = itemType.val.(error)
			return nil
		}

		if itemType.typ == BinaryTypeEOF {
			return nil
		}

		// NullMarker closes the innermost subtree; at the root there is
		// nothing to close, so it is consumed as a no-op
		if itemType.typ == BinaryTypeNullMarker {
			if len(bp.stack) > 0 {
				bp.stack = bp.stack[:len(bp.stack)-1]
			}
			return parseNextValue
		}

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

		itemVal := bp.lex.nextItem()

		if itemVal.typ == BinaryTypeEOF {
			bp.err = errors.New("unexpected vdf binary EOF while parsing value")
			return nil
		}

		if itemVal.typ == BinaryTypeError {
			bp.err = itemVal.val.(error)
			return nil
		}

		item := &KeyValues{
			Key:        itemKey.val.(string),
			Type:       itemType.typ,
			TypedValue: itemVal.val,
		}
		// containers keep TypedValue nil; only leaf records carry one

		if itemType.typ == BinaryTypeNone {
			if len(bp.stack) == 0 {
				bp.kv = append(bp.kv, item)
			} else {
				bp.stack[len(bp.stack)-1].Values = append(bp.stack[len(bp.stack)-1].Values, item)
			}
			bp.stack = append(bp.stack, item)

		} else {
			// Typed values attach to the enclosing list, like
			// KVPacker::ReadAsBinary; at the root that is the root list.
			if len(bp.stack) == 0 {
				bp.kv = append(bp.kv, item)
			} else {
				bp.stack[len(bp.stack)-1].Values = append(bp.stack[len(bp.stack)-1].Values, item)
			}
		}
	}
}

func ReadBinary(reader io.Reader) (ValveDataFile, error) {

	p := newBinaryParser(newBinaryLexer(reader))
	if err := p.run(); err != nil {
		return nil, p.err
	}

	return p.kv, nil
}
