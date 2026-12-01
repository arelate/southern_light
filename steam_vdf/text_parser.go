package steam_vdf

import (
	"errors"
	"io"
	"strings"
)

type textParseStateFn func(parser *textParser) textParseStateFn

// textParser turns the lexer's token stream into a tree. It mirrors the
// two nesting levels of Valve's reader: parseTextKey holds the "key
// position" of both KeyValues::LoadFromBuffer (root) and
// KeyValues::RecursiveLoadFromBuffer (blocks), and parseTextValue consumes
// whatever follows a key. The distinction matters because at the root
// only "{" may follow a key, while inside a block any token becomes the
// value.
type textParser struct {
	lex     *textLexer
	last    *KeyValues
	stack   ValveDataFile
	kv      ValveDataFile
	err     error
	pending *textLexItem        // one-token pushback for the look-ahead
	rejects map[*KeyValues]bool // nodes rejected by conditionals
}

func newTextParser(lex *textLexer) *textParser {
	p := &textParser{
		lex: lex,
		kv:  make(ValveDataFile, 0),
	}
	return p
}

// nextItem honors the pending slot. The lexer is channel-driven and
// cannot seek, so the one-token look-ahead Valve implements with
// CUtlBuffer::SeekGet is mirrored by pushing the token back here.
func (tp *textParser) nextItem() textLexItem {
	if tp.pending != nil {
		it := *tp.pending
		tp.pending = nil
		return it
	}
	return tp.lex.nextItem()
}

func (tp *textParser) unread(it textLexItem) {
	tp.pending = &it
}

// reject flags a node created under a failing conditional. The node keeps
// parsing (children included) and is dropped once the tree is complete,
// mirroring Valve, which builds the node, parses its contents, and only
// then clears or unlinks it.
func (tp *textParser) reject(kv *KeyValues) {
	if tp.rejects == nil {
		tp.rejects = make(map[*KeyValues]bool)
	}
	tp.rejects[kv] = true
}

// evaluateConditional mirrors KeyValues::EvaluateConditional. Flags are
// matched case-insensitively as substrings, in the same order the C++
// checks them, so a token mentioning several flags resolves to the first
// one; a leading '!' negates without affecting the search. Valve's checks
// are runtime platform queries; this module assumes the desktop Steam
// client, where only $WIN32 and $WINDOWS are true.
func evaluateConditional(str string) bool {
	if str == "" {
		return false
	}
	if str[0] == '[' {
		str = str[1:]
	}
	bNot := strings.HasPrefix(str, "!")
	str = strings.ToLower(str)
	switch {
	case strings.Contains(str, "$deck"):
		return false != bNot
	case strings.Contains(str, "$x360"):
		return false != bNot
	case strings.Contains(str, "$win32"):
		return true != bNot
	case strings.Contains(str, "$windows"):
		return true != bNot
	case strings.Contains(str, "$osx"):
		return false != bNot
	case strings.Contains(str, "$linux"):
		return false != bNot
	case strings.Contains(str, "$posix"):
		return false != bNot
	}
	return false
}

func (tp *textParser) run() error {
	for st := parseTextKey; st != nil; {
		st = st(tp)
	}
	if tp.err != nil {
		return tp.err
	}
	// drop conditionally rejected nodes. Valve clears a rejected root key
	// and unlinks a rejected child after its contents have been parsed;
	// pruning the finished tree has the same effect on the result.
	out := tp.kv[:0]
	for _, kv := range tp.kv {
		if tp.rejects[kv] {
			continue
		}
		pruneRejected(kv, tp.rejects)
		out = append(out, kv)
	}
	tp.kv = out
	return nil
}

// pruneRejected removes rejected subtrees in place. Reusing the Values
// slice keeps the relative order of surviving siblings.
func pruneRejected(nv *KeyValues, rejects map[*KeyValues]bool) {
	out := nv.Values[:0]
	for _, v := range nv.Values {
		if rejects[v] {
			continue
		}
		pruneRejected(v, rejects)
		out = append(out, v)
	}
	nv.Values = out
}

func parseTextKey(tp *textParser) textParseStateFn {
	for {
		item := tp.nextItem()
		switch item.typ {
		case textItemKeyValue:
			tp.last = &KeyValues{Key: item.val}
			if len(tp.stack) == 0 {
				tp.kv = append(tp.kv, tp.last)
			} else {
				tp.stack[len(tp.stack)-1].Values = append(tp.stack[len(tp.stack)-1].Values, tp.last)
			}
			return parseTextValue
		case textItemRightCurlyBracket:
			// closes the innermost block; a stray brace at the root has
			// no block to close and is ignored
			if len(tp.stack) > 0 {
				tp.stack = tp.stack[:len(tp.stack)-1]
			}
			return parseTextKey
		case textItemEOF:
			return breakParse
		case textItemError:
			tp.err = errors.New(item.val)
			return breakParse
		default:
			tp.err = errors.New("unhandled parseTextKey item type")
			return breakParse
		}
	}
}

func breakParse(_ *textParser) textParseStateFn {
	return nil
}

func parseTextValue(tp *textParser) textParseStateFn {
	item := tp.nextItem()
	accepted := true
	if item.cond {
		// conditional between key and value/brace: Valve evaluates the
		// tag, then reads the token it actually wanted
		accepted = evaluateConditional(item.val)
		item = tp.nextItem()
	}
	if !accepted {
		// the node is still parsed, then discarded
		tp.reject(tp.last)
	}
	switch item.typ {
	case textItemKeyValue:
		if item.cond {
			// a tag directly after the first one is malformed; Valve
			// stops parsing the block here
			tp.err = errors.New("got conditional between key and value")
			return breakParse
		}
		if len(tp.stack) > 0 {
			tp.last.Value = &item.val
			// after a value, Valve reads one extra token to spot a
			// trailing conditional tag; anything else is pushed back
			peek := tp.nextItem()
			if peek.cond {
				if !evaluateConditional(peek.val) {
					tp.reject(tp.last)
				}
			} else {
				tp.unread(peek)
			}
			return parseTextKey
		}
		// at the root, a token that is not "{" after a key is an error.
		// Valve keeps the key as an empty node and continues; this parser
		// aborts the whole file.
		tp.err = errors.New("LoadFromBuffer: missing {")
		return nil
	case textItemLeftCurlyBracket:
		tp.stack = append(tp.stack, tp.last)
		return parseTextKey
	case textItemRightCurlyBracket:
		if len(tp.stack) > 0 {
			// a "}" where a value was expected means the entry has no
			// value; Valve reports it and stops parsing the block
			tp.err = errors.New("got } in key")
		} else {
			tp.err = errors.New("missing {")
		}
		return breakParse
	case textItemEOF:
		if len(tp.stack) > 0 {
			// stream ended before a value was read
			tp.err = errors.New("null key")
		} else {
			tp.err = errors.New("missing {")
		}
		return breakParse
	case textItemError:
		tp.err = errors.New(item.val)
		return breakParse
	default:
		tp.err = errors.New("unhandled parseTextValue item type")
		return breakParse
	}
}

// ReadText parses Valve text-format KeyValues. It aborts on the first
// error and returns no tree; Valve instead recovers and keeps a partial
// tree with the error reported.
func ReadText(reader io.Reader) (ValveDataFile, error) {

	sb := &strings.Builder{}

	if _, err := io.Copy(sb, reader); err != nil {
		return nil, err
	}

	p := newTextParser(newTextLexer(sb.String()))
	if err := p.run(); err != nil {
		return nil, p.err
	}

	return p.kv, nil
}
