package steam_vdf

import (
	"errors"
	"io"
	"strconv"
	"strings"
	"unicode/utf16"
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
	conds   map[Conditional]any // caller-supplied true flags for EvaluateConditional
	err     error
	pending *textLexItem       // one-token pushback for the look-ahead
	rejects map[*KeyValues]any // nodes rejected by conditionals
}

func newTextParser(lex *textLexer, conds []Conditional) *textParser {
	p := &textParser{
		lex:   lex,
		kv:    make(ValveDataFile, 0),
		conds: conditionalContext(conds),
	}
	return p
}

// conditionalContext indexes the caller-supplied flags for lookup,
// lowercased so any spelling matches the way Valve's stristr does.
func conditionalContext(conds []Conditional) map[Conditional]any {
	m := make(map[Conditional]any, len(conds))
	for _, c := range conds {
		m[Conditional(strings.ToLower(string(c)))] = nil
	}
	return m
}

// nextItem honors the pending slot. The lexer is channel-driven and
// cannot seek, so the one-token look-ahead Valve implements with
// CUtlBuffer::SeekGet is mirrored by pushing the token back here.
// An item's overflow flag is deliberately not acted on: Valve's
// " ReadToken overflow" report is console spew that never fails the
// load, and the module has no channel for it.
func (tp *textParser) nextItem() textLexItem {
	if tp.pending != nil {
		it := *tp.pending
		tp.pending = nil
		return it
	}
	return tp.lex.nextItem()
}

// addSoftError attaches a non-fatal report to the node it relates to.
// Valve routes these through its error stack (console spew, with the key
// chain as context) without failing the load; the parse continues and the
// tree is kept. Enumerate them with ValveDataFile.SoftErrors.
func (kv *KeyValues) addSoftError(msg string) {
	kv.SoftErrors = append(kv.SoftErrors, msg)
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
		tp.rejects = make(map[*KeyValues]any)
	}
	tp.rejects[kv] = true
}

// evaluateConditional mirrors KeyValues.cpp EvaluateConditional: tags
// are matched case-insensitively as substrings, in the order the C++
// checks them, so a token naming several flags resolves to the first
// one; a leading '!' negates the resolved flag, but an unknown flag is
// false with or without negation. Truth is caller-supplied — the
// variadic context of ReadText names the flags that resolve true; with
// none given, ReadText assumes the desktop Steam client, where Valve's
// checks make $win32 and $windows true and every other flag false.
func (tp *textParser) evaluateConditional(str string) bool {
	if str == "" {
		return false
	}
	if str[0] == '[' {
		str = str[1:]
	}
	bNot := strings.HasPrefix(str, "!")
	str = strings.ToLower(str)
	for _, c := range conditionals {
		if strings.Contains(str, string(c)) {
			_, bValid := tp.conds[c]
			if bNot {
				return !bValid
			}
			return bValid
		}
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
	// pruning the finished tree has the same effect on the result. The
	// reports of pruned subtrees are hoisted into the nearest surviving
	// root: prepended when a later root survives (their reports preceded
	// that root's reports in parse order), appended to the last surviving
	// root otherwise. A rejected root with no surviving sibling leaves
	// its reports without a carrier, so they are dropped.
	out := tp.kv[:0]
	var hoisted []string
	for _, kv := range tp.kv {
		if _, ok := tp.rejects[kv]; ok {
			hoisted = append(hoisted, collectSoftErrors(kv)...)
			continue
		}
		pruneRejected(kv, tp.rejects)
		if len(hoisted) > 0 {
			kv.SoftErrors = append(hoisted, kv.SoftErrors...)
			hoisted = nil
		}
		out = append(out, kv)
	}
	if len(hoisted) > 0 && len(out) > 0 {
		last := out[len(out)-1]
		last.SoftErrors = append(last.SoftErrors, hoisted...)
	}
	tp.kv = out
	return nil
}

// pruneRejected removes rejected subtrees in place. Reusing the Values
// slice keeps the relative order of surviving siblings. Reports attached
// to pruned nodes survive: they are hoisted into the nearest surviving
// ancestor and prepended, because those reports happened while the pruned
// subtree parsed — before any end-of-stream report the ancestor collected
// itself.
func pruneRejected(nv *KeyValues, rejects map[*KeyValues]any) {
	var hoisted []string
	out := nv.Values[:0]
	for _, v := range nv.Values {
		if _, ok := rejects[v]; ok {
			hoisted = append(hoisted, collectSoftErrors(v)...)
			continue
		}
		pruneRejected(v, rejects)
		out = append(out, v)
	}
	nv.Values = out
	if len(hoisted) > 0 {
		nv.SoftErrors = append(hoisted, nv.SoftErrors...)
	}
}

// collectSoftErrors gathers a subtree's reports in enumeration order
// (post-order), used when a whole subtree is pruned.
func collectSoftErrors(nv *KeyValues) []string {
	var out []string
	for _, v := range nv.Values {
		out = append(out, collectSoftErrors(v)...)
	}
	return append(out, nv.SoftErrors...)
}

func parseTextKey(tp *textParser) textParseStateFn {
	for {
		item := tp.nextItem()
		switch item.typ {
		case textItemKeyValue:
			if item.val == "" && len(tp.stack) > 0 {
				// an empty token where a key name was expected: Valve
				// reports it and abandons the block without creating the
				// key. The empty token is consumed, so the enclosing
				// block carries on with the next one. The report has no
				// key of its own — Valve's error context is still the
				// previous key's, stale — so it attaches to the
				// enclosing block's node.
				tp.stack[len(tp.stack)-1].addSoftError("got empty keyname")
				tp.stack = tp.stack[:len(tp.stack)-1]
				return parseTextKey
			}
			if len(tp.stack) == 0 {
				// root loop: an empty first token ends the parse
				// silently, and #include/#base are macros rather than
				// keys — the filename token is consumed and skipped
				// (ParseIncludedKeys needs a filesystem the module does
				// not have)
				if item.val == "" {
					return breakParse
				}
				if strings.EqualFold(item.val, "#include") ||
					strings.EqualFold(item.val, "#base") {
					_ = tp.nextItem()
					continue
				}
			}
			tp.last = &KeyValues{Key: item.val}
			if len(tp.stack) == 0 {
				tp.kv = append(tp.kv, tp.last)
			} else {
				tp.stack[len(tp.stack)-1].Values = append(tp.stack[len(tp.stack)-1].Values, tp.last)
			}
			return parseTextValue
		case textItemLeftCurlyBracket:
			// at a key position "{" is an ordinary key name: Valve's
			// key-position check only looks for "}"
			tp.last = &KeyValues{Key: item.val}
			if len(tp.stack) == 0 {
				tp.kv = append(tp.kv, tp.last)
			} else {
				tp.stack[len(tp.stack)-1].Values = append(tp.stack[len(tp.stack)-1].Values, tp.last)
			}
			return parseTextValue
		case textItemRightCurlyBracket:
			if len(tp.stack) > 0 {
				// closes the innermost block
				tp.stack = tp.stack[:len(tp.stack)-1]
				return parseTextKey
			}
			// at the root a closing brace is an ordinary key name; the
			// do-while then expects a "{" as usual
			tp.last = &KeyValues{Key: item.val}
			tp.kv = append(tp.kv, tp.last)
			return parseTextValue
		case textItemEOF:
			// every open block reads the EOF at its key position and
			// reports it before returning; the root do-while exits
			// silently. The innermost frame reads first, so reports
			// attach from the top of the stack down.
			for i := len(tp.stack) - 1; i >= 0; i-- {
				tp.stack[i].addSoftError("got EOF instead of keyname")
			}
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
		accepted = tp.evaluateConditional(item.val)
		item = tp.nextItem()
	}
	switch item.typ {
	case textItemKeyValue:
		if item.cond {
			if len(tp.stack) > 0 {
				// a tag directly after the first one is malformed; Valve
				// reports it and stops parsing the block. The tag is
				// consumed and the node stays in the tree: the removal
				// check is only reached at a normal iteration end.
				tp.last.addSoftError("got conditional between key and value")
				tp.stack = tp.stack[:len(tp.stack)-1]
				return parseTextKey
			}
			// at the root the tag token simply fails the "{" check
			tp.last.addSoftError("missing {")
		} else if len(tp.stack) > 0 {
			// SetStringValue plus the typed-value block: the raw token is
			// kept as Value and the classified form as Type/TypedValue,
			// so a text-parsed tree round-trips through WriteBinary
			tp.last.Value = &item.val
			tp.last.Type, tp.last.TypedValue = inferValueTyped(item.val)
			// after a value, Valve reads one extra token to spot a
			// trailing conditional tag; anything else is pushed back.
			// The trailing tag re-evaluates acceptance, overwriting the
			// first tag's result like bAccepted is reassigned.
			peek := tp.nextItem()
			if peek.cond {
				accepted = tp.evaluateConditional(peek.val)
			} else {
				tp.unread(peek)
			}
		} else {
			// at the root, only "{" may follow a key. Valve reports
			// "missing {" and keeps the key without a value (the token is
			// consumed and dropped); the do-while continues with the next
			// token.
			tp.last.addSoftError("missing {")
		}
	case textItemLeftCurlyBracket:
		if len(tp.stack) >= 100 {
			// recursion overflow: Valve returns from the nested
			// RecursiveLoadFromBuffer immediately, leaving the key
			// valueless, so parsing continues in the enclosing block;
			// this iteration still ends normally
			tp.last.addSoftError("recursion overflow")
		} else {
			tp.stack = append(tp.stack, tp.last)
		}
	case textItemRightCurlyBracket:
		if len(tp.stack) > 0 {
			// a "}" where a value was expected means the entry has no
			// value; Valve reports it and stops parsing the block. The
			// brace is consumed, the node stays valueless in the tree,
			// and the enclosing block continues with the next token.
			tp.last.addSoftError("got } in key")
			tp.stack = tp.stack[:len(tp.stack)-1]
			return parseTextKey
		}
		// at the root a closing brace is not the "{" a key wants
		tp.last.addSoftError("missing {")
	case textItemEOF:
		if len(tp.stack) > 0 {
			// stream ended before a value was read; Valve reports it and
			// stops parsing the block, leaving the node valueless. The
			// enclosing blocks re-read the same end of input at their key
			// positions, so the EOF token is pushed back for them.
			tp.last.addSoftError("got NULL key")
			tp.stack = tp.stack[:len(tp.stack)-1]
		} else {
			// at the root the stream end is not the "{" a key wants
			tp.last.addSoftError("missing {")
		}
		// the EOF item is pushed back in both branches: the key state
		// reads it as pending instead of pulling the zero item the
		// closed lexer channel yields from now on, which would surface
		// as a bogus parse error
		tp.unread(item)
		return parseTextKey
	case textItemError:
		tp.err = errors.New(item.val)
		return breakParse
	default:
		tp.err = errors.New("unhandled parseTextValue item type")
		return breakParse
	}
	// a normal iteration end is what reaches Valve's removal check: a
	// node whose leading tag failed is discarded here, after its
	// contents have parsed
	if !accepted {
		tp.reject(tp.last)
	}
	return parseTextKey
}

// inferValueTyped mirrors KeyValues.cpp RecursiveLoadFromBuffer's
// typed-value block: it classifies the token so a text-parsed leaf
// carries the same typed form binary parsing produces, which is what
// WriteBinary emits. An empty token keeps TYPE_STRING with an empty
// value; an 18-byte "0x" + 16-hex token is TYPE_UINT64 — Valve's manual
// digit loop never rejects, so this follows the oracle's strict hex
// reading and falls back to TYPE_STRING; a token strtod scans to the end
// (and further than strtol) is TYPE_FLOAT, stored 32-bit like m_flValue;
// a token strtol scans fully without overflowing a 64-bit long is
// TYPE_INT, truncated to 32 bits like m_iValue; anything else keeps
// TYPE_STRING with the raw token.
func inferValueTyped(value string) (BinaryType, any) {
	n := len(value)
	if n == 0 {
		return BinaryTypeString, ""
	}
	if n == 18 && value[0] == '0' && value[1] == 'x' {
		if v, err := strconv.ParseUint(value[2:18], 16, 64); err == nil {
			return BinaryTypeUint64, v
		}
		return BinaryTypeString, value
	}
	mag, neg, iEnd, overflow, ok := cStrtol(value)
	fval, fEnd, fok := cStrtod(value)
	if fok && fEnd > iEnd && fEnd == n {
		return BinaryTypeFloat, float32(fval)
	}
	if ok && iEnd == n && !overflow {
		v := int64(mag)
		if neg {
			v = -v
		}
		return BinaryTypeInt, uint32(v)
	}
	return BinaryTypeString, value
}

// isCSpace reports C-locale isspace, the byte set strtol skips and
// ReadToken breaks unquoted tokens on.
func isCSpace(b byte) bool {
	switch b {
	case '\t', '\n', '\v', '\f', '\r', ' ':
		return true
	}
	return false
}

// strtol's long bounds on a 64-bit long. The overflow test is inclusive
// (>= LONG_MAX, or negated magnitude >= |LONG_MIN|), so a token spelling
// LONG_MAX exactly classifies as string even though a real strtol would
// not set ERANGE there.
const (
	longMax    = (uint64(1) << 63) - 1
	longMinMag = uint64(1) << 63
)

// cStrtol mirrors strtol(value, &end, 10): leading C-locale isspace,
// optional sign, then base-10 digits. The magnitude, sign, consumed
// length and a 64-bit-long overflow flag come back; ok is false when no
// digits follow the optional sign. Runs longer than 19 digits are past
// LONG_MAX and LONG_MIN either way, shorter ones are compared exactly.
func cStrtol(s string) (mag uint64, neg bool, end int, overflow, ok bool) {
	i := 0
	for i < len(s) && isCSpace(s[i]) {
		i++
	}
	j := i
	if j < len(s) && (s[j] == '+' || s[j] == '-') {
		neg = s[j] == '-'
		j++
	}
	k := j
	for k < len(s) && s[k] >= '0' && s[k] <= '9' {
		k++
	}
	if k == j {
		return 0, false, 0, false, false
	}
	if k-j > 19 {
		return 0, neg, k, true, true
	}
	m, err := strconv.ParseUint(s[j:k], 10, 64)
	if err != nil {
		return 0, neg, k, true, true // unreachable: 19 digits fit uint64
	}
	mag = m
	if neg {
		overflow = mag >= longMinMag // -mag <= LONG_MIN
	} else {
		overflow = mag >= longMax // +mag >= LONG_MAX
	}
	return mag, neg, k, overflow, true
}

// cStrtod mirrors the oracle's strtod approximation for the token grammar
// KeyValues feeds it: optional sign, digits, optional fraction, optional
// exponent — no leading-whitespace skip, no hex, no inf/nan. end is the
// consumed length; ok is false when no digits were seen.
func cStrtod(s string) (val float64, end int, ok bool) {
	n := len(s)
	j := 0
	if j < n && (s[j] == '+' || s[j] == '-') {
		j++
	}
	k := j
	seen := false
	for k < n && s[k] >= '0' && s[k] <= '9' {
		k++
		seen = true
	}
	if k < n && s[k] == '.' {
		k++
		for k < n && s[k] >= '0' && s[k] <= '9' {
			k++
			seen = true
		}
	}
	if !seen {
		return 0, 0, false
	}
	if k < n && (s[k] == 'e' || s[k] == 'E') {
		m := k + 1
		if m < n && (s[m] == '+' || s[m] == '-') {
			m++
		}
		m2 := m
		for m2 < n && s[m2] >= '0' && s[m2] <= '9' {
			m2++
		}
		if m2 > m {
			k = m2
		}
	}
	// a range error keeps the ±Inf value, like Python's float()
	val, _ = strconv.ParseFloat(s[0:k], 64)
	return val, k, true
}

// ReadText parses Valve text-format KeyValues. Fatal errors abort the
// parse and return no tree; non-fatal reports are attached to the nodes
// they relate to (see ValveDataFile.SoftErrors), like Valve, which keeps
// the loaded tree. The variadic conditions name the platform flags that
// EvaluateConditional resolves as true; with none given the desktop
// Steam client is assumed.
func ReadText(reader io.Reader, conds ...Conditional) (ValveDataFile, error) {

	sb := &strings.Builder{}

	if _, err := io.Copy(sb, reader); err != nil {
		return nil, err
	}
	data := sb.String()

	// UTF-16LE BOM: the string-based LoadFromBuffer translates the rest
	// of the buffer to UTF-8 (V_UnicodeToUTF8) before parsing. Unpaired
	// surrogates decode as U+FFFD, matching the conversion's replacement
	// behavior. A big-endian BOM gets no such treatment and parses as
	// ordinary (garbage) bytes.
	if len(data) >= 2 && data[0] == 0xFF && data[1] == 0xFE {
		data = utf16LeToUtf8(data[2:])
	}

	// the buffer is a C string: everything after the first NUL byte is
	// never parsed (Q_strlen)
	if i := strings.IndexByte(data, 0); i >= 0 {
		data = data[:i]
	}

	p := newTextParser(newTextLexer(data), conds)
	if err := p.run(); err != nil {
		return nil, p.err
	}

	return p.kv, nil
}

// utf16LeToUtf8 decodes little-endian UTF-16 code units (surrogate pairs
// combined, unpaired units replaced with U+FFFD) and re-encodes UTF-8.
func utf16LeToUtf8(s string) string {
	units := make([]uint16, 0, len(s)/2)
	for i := 0; i+1 < len(s); i += 2 {
		units = append(units, uint16(s[i])|uint16(s[i+1])<<8)
	}
	return string(utf16.Decode(units))
}
