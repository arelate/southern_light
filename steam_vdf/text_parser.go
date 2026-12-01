package steam_vdf

import (
	"errors"
	"io"
	"strings"
)

type textParseStateFn func(parser *textParser) textParseStateFn

type textParser struct {
	lex     *textLexer
	last    *KeyValues
	stack   ValveDataFile
	kv      ValveDataFile
	err     error
	pending *textLexItem        // one-item pushback (buf.SeekGet back)
	rejects map[*KeyValues]bool // nodes rejected by conditionals
}

func newTextParser(lex *textLexer) *textParser {
	p := &textParser{
		lex: lex,
		kv:  make(ValveDataFile, 0),
	}
	return p
}

// nextItem honors the one-item pushback used to mirror the ReadToken look-ahead.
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

func (tp *textParser) reject(kv *KeyValues) {
	if tp.rejects == nil {
		tp.rejects = make(map[*KeyValues]bool)
	}
	tp.rejects[kv] = true
}

// evaluateConditional mirrors KeyValues::EvaluateConditional:
// case-insensitive substring match, first
// matching flag wins, '!' negates. The Steam client reports
// $WIN32/$WINDOWS true and every other flag false.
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
	// drop nodes rejected by conditionals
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
		// (nested) / (root): conditional between key and value/brace;
		// the real token follows
		accepted = evaluateConditional(item.val)
		item = tp.nextItem()
	}
	if !accepted {
		// node is still parsed, then discarded
		tp.reject(tp.last)
	}
	switch item.typ {
	case textItemKeyValue:
		if item.cond {
			tp.err = errors.New("got conditional between key and value")
			return breakParse
		}
		if len(tp.stack) > 0 {
			tp.last.Value = &item.val
			// look ahead one token for a conditional tag;
			// consume if present, otherwise seek back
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
		// (root, token consumed and discarded)
		tp.err = errors.New("LoadFromBuffer: missing {")
		return nil
	case textItemLeftCurlyBracket:
		tp.stack = append(tp.stack, tp.last)
		return parseTextKey
	case textItemRightCurlyBracket:
		if len(tp.stack) > 0 {
			tp.err = errors.New("got } in key")
		} else {
			tp.err = errors.New("missing {")
		}
		return breakParse
	case textItemEOF:
		if len(tp.stack) > 0 {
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
