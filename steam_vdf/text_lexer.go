package steam_vdf

import (
	"fmt"
	"strings"
	"text/scanner"
	"unicode/utf8"
)

const (
	leftCurlyBracket  = '{'
	rightCurlyBracket = '}'
	quotationMark     = '"'
)

// keyValuesTokenSize mirrors KEYVALUES_TOKEN_SIZE: the shared token
// buffer every ReadToken result is copied into. Tokens longer than this
// minus one byte are cut: quoted tokens silently (GetDelimitedString
// drops the excess), unquoted tokens with a console-only
// " ReadToken overflow" report that does not fail the load.
const keyValuesTokenSize = 4096

type textLexItem struct {
	typ      textItemType
	val      string
	cond     bool // unquoted token containing [...] (ReadToken wasConditional)
	overflow bool // token exceeded the token buffer and was truncated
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
	tl.items <- textLexItem{t, tl.input[tl.start:tl.pos], false, false}
	tl.start = tl.pos
}

// lexText scans the next token, mirroring KeyValues::ReadToken plus CUtlBuffer::EatCPPComment:
//   - whitespace is skipped
//   - "//" line comments are skipped to end of line
//   - quoted tokens are parsed by lexTextKeyValue
//   - "{" and "}" are single-character control tokens
//   - anything else is an unquoted token, read until whitespace or a
//     control character ('"', '{', '}')
//
// isSpace mirrors CUtlBuffer::EatWhiteSpace's isspace check: the C
// locale set (space, \t, \n, \v, \f, \r). unicode.IsSpace would treat
// U+00A0 and friends as separators, but in Valve's byte-wise text reader
// they are token content.
func isSpace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\v' || r == '\f' || r == '\r'
}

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
			if !isSpace(r) {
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
			if r == scanner.EOF || isSpace(r) ||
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
		// token buffer overflow: the first keyValuesTokenSize-1 bytes are
		// kept, the excess bytes are scanned and dropped. Valve reports
		// the overflow for console spew only, so it is carried on the item
		// and not surfaced as a parse error.
		content := tl.input[tl.start:tl.pos]
		overflow := len(content) > keyValuesTokenSize-1
		if overflow {
			content = content[:keyValuesTokenSize-1]
		}
		tl.items <- textLexItem{textItemKeyValue, content, wasConditional, overflow}
		tl.start = tl.pos
	}
}

// lexTextKeyValue scans the inside of a quoted token. It is entered with
// start just past the opening quote and consumes through the closing
// quote, mirroring CUtlBuffer::GetDelimitedString with
// CUtlNoEscConversion — Valve's default, raw mode: every byte up to the
// next quote is verbatim content, backslashes are ordinary data, quoted
// tokens may span newlines, and an unterminated token simply runs to end
// of file. (Valve's UsesEscapeSequences(true) mode, which decodes \n and
// friends, is not implemented here. It is primarily a game-content
// feature — files authored with CUtlBuffer escape conversion; Steam's
// own configuration files don't use escape sequences, so raw mode is
// what they need.)
//
// Scope decision, recorded for future work: escape mode stays
// unimplemented as a knob. Implementing it means touching both sides of
// the round trip at once — the reader (this lexer's decode plus the
// parser's token handling) and the writer (writeConvertedString must
// double backslashes when the flag is set, like WriteConvertedString
// does under m_bHasEscapeSequences). Adding one half alone makes saved
// text unparseable or parsed text unsavable, so the knob has to be a
// reader+writer pair or not at all.
func lexTextKeyValue(tl *textLexer) textLexStateFn {
	for {
		if tl.peek() == quotationMark {
			// GetDelimitedString copies at most keyValuesTokenSize-1
			// content bytes and truncates the rest silently
			content := tl.input[tl.start:tl.pos]
			if len(content) > keyValuesTokenSize-1 {
				content = content[:keyValuesTokenSize-1]
			}
			tl.items <- textLexItem{textItemKeyValue, content, false, false}
			tl.start = tl.pos
			tl.next()
			// reset start so the next token cannot swallow the quote
			tl.ignore()
			return lexText
		}
		if tl.next() == scanner.EOF {
			break
		}
	}
	// unterminated: emit what was read (capped like any quoted token);
	// the parser notices the missing close when the stream ends
	content := tl.input[tl.start:tl.pos]
	if len(content) > keyValuesTokenSize-1 {
		content = content[:keyValuesTokenSize-1]
	}
	tl.items <- textLexItem{textItemKeyValue, content, false, false}
	tl.start = tl.pos
	return lexText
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
