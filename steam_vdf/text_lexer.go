package steam_vdf

import (
	"fmt"
	"strings"
	"text/scanner"
	"unicode"
	"unicode/utf8"
)

const (
	leftCurlyBracket  = '{'
	rightCurlyBracket = '}'
	quotationMark     = '"'
)

type textLexItem struct {
	typ  textItemType
	val  string
	cond bool // unquoted token containing [...] (ReadToken's wasConditional)
}

type textItemType int

const (
	textItemEOF textItemType = iota - 1
	textItemError
	textItemKeyValue
	textItemLeftCurlyBracket
	textItemRightCurlyBracket
)

type textLexStateFn func(*textLexer) textLexStateFn

// textLexer runs a state-machine lexer: state functions consume the input
// and emit tokens into a channel until they return nil. start and pos
// delimit the token being scanned; width is the size of the last rune
// read and backs up peek/backup.
type textLexer struct {
	input string
	start int
	pos   int
	width int
	items chan textLexItem
}

func newTextLexer(input string) *textLexer {
	l := &textLexer{
		input: input,
		items: make(chan textLexItem),
	}
	go l.run()
	return l
}

func (tl *textLexer) run() {
	for st := lexText; st != nil; {
		st = st(tl)
	}
	close(tl.items)
}

func (tl *textLexer) emit(t textItemType) {
	tl.items <- textLexItem{t, tl.input[tl.start:tl.pos], false}
	tl.start = tl.pos
}

// emitCond sets the wasConditional flag on an unquoted token.
func (tl *textLexer) emitCond(t textItemType, cond bool) {
	tl.items <- textLexItem{t, tl.input[tl.start:tl.pos], cond}
	tl.start = tl.pos
}

// lexText scans the next token, mirroring KeyValues::ReadToken plus CUtlBuffer::EatCPPComment:
//   - whitespace is skipped
//   - "//" line comments are skipped to end of line
//   - quoted tokens are parsed by lexTextKeyValue
//   - "{" and "}" are single-character control tokens
//   - anything else is an unquoted token, read until whitespace or a
//     control character ('"', '{', '}')
func lexText(tl *textLexer) textLexStateFn {
	for {
		// eat whitespace. CUtlBuffer::EatWhiteSpace uses C isspace (ASCII
		// only); this lexer accepts the full Unicode space set, so files
		// using non-breaking spaces as layout parse cleanly here.
		for {
			r := tl.next()
			if r == scanner.EOF {
				tl.emit(textItemEOF)
				return nil
			}
			if !unicode.IsSpace(r) {
				tl.backup()
				break
			}
			tl.ignore()
		}
		// eat line comments. CUtlBuffer::EatCPPComment only recognizes
		// "//" through end of line; C-style block comments are not part
		// of the format and lex as unquoted tokens.
		if strings.HasPrefix(tl.input[tl.pos:], "//") {
			for {
				r := tl.next()
				if r == '\n' || r == scanner.EOF {
					break
				}
			}
			tl.ignore()
			continue
		}
		r := tl.peek()
		switch r {
		case quotationMark:
			tl.next()
			tl.ignore()
			return lexTextKeyValue
		case leftCurlyBracket:
			tl.next()
			tl.emit(textItemLeftCurlyBracket)
			continue
		case rightCurlyBracket:
			tl.next()
			tl.emit(textItemRightCurlyBracket)
			continue
		}
		// unquoted token: read until whitespace or a control character;
		// a '[' ... ']' pair marks a conditional
		bConditionalStart := false
		wasConditional := false
		for {
			r := tl.next()
			if r == scanner.EOF || unicode.IsSpace(r) ||
				r == quotationMark || r == leftCurlyBracket || r == rightCurlyBracket {
				tl.backup()
				break
			}
			if r == '[' {
				bConditionalStart = true
			}
			if r == ']' && bConditionalStart {
				wasConditional = true
			}
		}
		tl.emitCond(textItemKeyValue, wasConditional)
	}
}

// lexTextKeyValue scans the inside of a quoted token. It is entered with
// start just past the opening quote and consumes through the closing
// quote. A backslash before '\\' or '"' does not terminate the token
// (Valve's escape mode); sequences are otherwise passed through
// uninterpreted. A newline or EOF before the closing quote is an error.
func lexTextKeyValue(tl *textLexer) textLexStateFn {
	for {
		if tl.peek() == quotationMark {
			tl.emit(textItemKeyValue)
			tl.next()
			return lexText
		}
		r := tl.next()
		if r == '\\' {
			if tl.peek() == '\\' {
				tl.next()
				continue
			}
			if tl.peek() == quotationMark {
				tl.next()
				continue
			}
		}
		if isText(r) {
			continue
		}
		if r == scanner.EOF || r == '\n' {
			return tl.errorf("unclosed key value")
		}
		return tl.errorf("bad key value syntax: %q", tl.input[tl.start:tl.pos])
	}
}

func (tl *textLexer) next() (rune rune) {
	if tl.pos >= len(tl.input) {
		tl.width = 0
		return scanner.EOF
	}
	rune, tl.width = utf8.DecodeRuneInString(tl.input[tl.pos:])
	tl.pos += tl.width
	return rune
}

func (tl *textLexer) ignore() {
	tl.start = tl.pos
}

func (tl *textLexer) backup() {
	tl.pos -= tl.width
}

func (tl *textLexer) peek() rune {
	rn := tl.next()
	tl.backup()
	return rn
}

func (tl *textLexer) errorf(format string, args ...any) textLexStateFn {
	tl.items <- textLexItem{
		textItemError,
		fmt.Sprintf(format, args...),
		false,
	}
	return nil
}

func (tl *textLexer) nextItem() textLexItem {
	for {
		select {
		case item := <-tl.items:
			return item
		}
	}
}

// isText gates which runes may appear inside a quoted token. This is
// stricter than Valve, whose quoted-token reader accepts any byte until
// the closing quote; runes outside these Unicode categories produce a
// lexer error here.
func isText(r rune) bool {
	return unicode.IsNumber(r) ||
		unicode.IsLetter(r) ||
		unicode.IsPunct(r) ||
		unicode.IsSpace(r) ||
		unicode.IsSymbol(r)
}
