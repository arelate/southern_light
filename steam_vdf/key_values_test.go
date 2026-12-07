package steam_vdf

// Conformance tests derived from Valve's official KeyValues implementation
// (Source SDK 2013: tier1/KeyValues.cpp, tier1/kvpacker.cpp, tier1/utlbuffer.cpp).
//
// These tests encode the behavior of the C++ original, not the behavior of
// this module. A failing test therefore marks a divergence from Valve's
// parser/writer that was confirmed by differential analysis; see verify/
// for the full report. Run with: go test ./...
//
// Coverage: binary record reading (KVPacker), text tokenizing and block
// recovery (RecursiveLoadFromBuffer), conditional tags, duplicate-key,
// case-insensitive and empty-name lookup (FindKey), SoftErrors enumeration,
// WriteText escaping (WriteConvertedString), and the binary round trip.

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/boggydigital/testo"
)

// collectSofts gathers the SoftErrors enumeration into a slice for
// whole-list comparison.
func collectSofts(vdf ValveDataFile) []string {
	return slices.Collect(vdf.SoftErrors())
}

// valueIs asserts the node holds exactly want as its raw value.
func valueIs(t *testing.T, n *KeyValues, want string) {
	t.Helper()
	testo.Nil(t, n.Value, false)
	if n.Value != nil {
		testo.EqualValues(t, *n.Value, want)
	}
}

// valueless asserts the node keeps no raw value.
func valueless(t *testing.T, n *KeyValues) {
	t.Helper()
	testo.Nil(t, n.Value, true)
}

// Binary: a typed value that is a SIBLING of a nested subtree must attach to
// the subtree's parent. KVPacker::ReadAsBinary (kvpacker.cpp) pops the stack
// on the NULLMARKER and keeps appending to the enclosing list.
func TestValveConformanceBinarySiblingAfterNestedSubtree(t *testing.T) {
	// root { A { sub { z:int=1 }  y:int=2 } }
	data := []byte{
		0x00, 'A', 0x00, // NONE "A"
		0x00, 's', 'u', 'b', 0x00, //   NONE "sub"
		0x02, 'z', 0x00, 0x01, 0x00, 0x00, 0x00, //     INT "z" = 1
		0x08,                                    //   end sub
		0x02, 'y', 0x00, 0x02, 0x00, 0x00, 0x00, //   INT "y" = 2
		0x08, // end A
		0x08, // end root
	}
	vdf, err := ReadBinary(bytes.NewReader(data))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	a, atErr := vdf.At("A")
	testo.Error(t, atErr, false)
	if atErr != nil {
		t.FailNow()
	}
	testo.EqualValues(t, len(a.Values), 2)
	testo.EqualValues(t, a.Values[1].Key, "y")
}

// Binary: Valve writes WSTRING as a uint16 code-unit count followed by that
// many UTF-16LE code units, with NO terminator (kvpacker.cpp:111-118,
// PutWString/GetWString). A Valve-written blob must parse back exactly.
func TestValveConformanceBinaryWStringLengthPrefix(t *testing.T) {
	// root { r { ws = wstring "héllo" } }
	data := []byte{
		0x00, 'r', 0x00, // NONE "r"
		0x05, 'w', 's', 0x00, //   WSTRING "ws"
		0x05, 0x00, //   length = 5 code units
		'h', 0x00, 0xE9, 0x00, 'l', 0x00, 'l', 0x00, 'o', 0x00,
		0x08, // end r
		0x08, // end root
	}
	vdf, err := ReadBinary(bytes.NewReader(data))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	r, atErr := vdf.At("r")
	testo.Error(t, atErr, false)
	if atErr != nil || len(r.Values) != 1 {
		t.FailNow()
	}
	testo.EqualValues(t, r.Values[0].Key, "ws")
	got, _ := r.Values[0].TypedValue.(string)
	testo.EqualValues(t, got, "héllo")
}

// Binary: a truncated value must surface as an error, never a panic and never
// a silently-nil TypedValue. Valve reports "EOF while reading value" and
// aborts the read (kvpacker.cpp).
func TestValveConformanceBinaryTruncatedValue(t *testing.T) {
	defer func() {
		testo.Nil(t, recover(), true)
	}()
	// root { x:int=1 } with the int payload cut to 1 byte
	data := []byte{0x00, 'r', 0x00, 0x02, 'x', 0x00, 0x01}
	_, err := ReadBinary(bytes.NewReader(data))
	testo.Error(t, err, true)
}

// Binary: a root-level typed value is legal Valve output (WriteAsBinary can
// emit it) and must not panic the reader.
func TestValveConformanceBinaryRootTypedValue(t *testing.T) {
	defer func() {
		testo.Nil(t, recover(), true)
	}()
	data := []byte{0x02, 'x', 0x00, 0x2A, 0x00, 0x00, 0x00, 0x08} // INT "x" = 42
	vdf, err := ReadBinary(bytes.NewReader(data))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	testo.EqualValues(t, len(vdf), 1)
	testo.EqualValues(t, vdf[0].Key, "x")
}

// Binary: a text-parsed typed tree survives a WriteBinary/ReadBinary round
// trip with its type and value intact. RecursiveLoadFromBuffer classifies
// the raw token ("42" -> TYPE_INT) and WriteAsBinary emits the typed form.
func TestValveConformanceBinaryTypedRoundTrip(t *testing.T) {
	vdf, err := ReadText(strings.NewReader("\"p\" { \"n\" \"42\" }"))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	n, atErr := vdf.At("p", "n")
	testo.Error(t, atErr, false)
	if atErr != nil {
		t.FailNow()
	}
	testo.EqualValues(t, n.Type, BinaryTypeInt)
	testo.EqualValues(t, n.TypedValue, uint32(42))
	valueIs(t, n, "42")

	var buf bytes.Buffer
	testo.Error(t, WriteBinary(&buf, vdf), false)
	back, err := ReadBinary(bytes.NewReader(buf.Bytes()))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	n2, atErr := back.At("p", "n")
	testo.Error(t, atErr, false)
	if atErr != nil {
		t.FailNow()
	}
	testo.EqualValues(t, n2.Type, BinaryTypeInt)
	testo.EqualValues(t, n2.TypedValue, uint32(42))
}

// Text: unquoted keys and values are read by Valve's ReadToken
// (KeyValues.cpp:580-619) and must not be silently discarded.
func TestValveConformanceTextUnquotedKeyValue(t *testing.T) {
	src := "\"p\"\n{\n\tgame \"mod\"\n}\n"
	vdf, err := ReadText(strings.NewReader(src))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	game, atErr := vdf.At("p", "game")
	testo.Error(t, atErr, false)
	if atErr != nil {
		t.FailNow()
	}
	valueIs(t, game, "mod")
}

// Text: a "}" where a value was expected means the entry has no value. Valve
// reports "got } in key", leaves the node valueless in the tree, and the
// enclosing block continues with the next token (KeyValues.cpp
// RecursiveLoadFromBuffer). The token after the closed block is a root key,
// and a root key must open a brace — a plain value is consumed and dropped.
func TestValveConformanceTextMissingValueBeforeCloseBrace(t *testing.T) {
	vdf, err := ReadText(strings.NewReader("\"p\" { \"k\" } \"q\" \"v\""))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	testo.DeepEqual(t, collectSofts(vdf), []string{"got } in key", "missing {"})
	p, atErr := vdf.At("p")
	testo.Error(t, atErr, false)
	if atErr != nil || len(p.Values) != 1 {
		t.FailNow()
	}
	testo.EqualValues(t, p.Values[0].Key, "k")
	valueless(t, p.Values[0])
	q, atErr := vdf.At("q")
	testo.Error(t, atErr, false)
	if atErr != nil {
		t.FailNow()
	}
	valueless(t, q)
}

// Text: a stream that ends before a value was read reports "got NULL key"
// and stops parsing the block; the enclosing blocks re-read the same end of
// input at their key positions, reporting "got EOF instead of keyname"
// (KeyValues.cpp RecursiveLoadFromBuffer).
func TestValveConformanceTextEOFWhileReadingValue(t *testing.T) {
	vdf, err := ReadText(strings.NewReader("\"p\" { \"q\" { \"k\""))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	testo.DeepEqual(t, collectSofts(vdf), []string{"got NULL key", "got EOF instead of keyname"})
	k, atErr := vdf.At("p", "q", "k")
	testo.Error(t, atErr, false)
	if atErr != nil {
		t.FailNow()
	}
	valueless(t, k)
}

// Text: a conditional tag directly after the first one is malformed. Valve
// reports "got conditional between key and value" and stops parsing the
// block; the node stays in the tree and the enclosing block carries on
// (KeyValues.cpp:2507-2512).
func TestValveConformanceTextConditionalBetweenKeyAndValue(t *testing.T) {
	vdf, err := ReadText(strings.NewReader(
		"\"p\" { \"k\" [$WIN32] [$WIN32] \"v\" \"w\" }"), CondWin32)
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	testo.DeepEqual(t, collectSofts(vdf),
		[]string{"got conditional between key and value", "missing {", "missing {"})
	k, atErr := vdf.At("p", "k")
	testo.Error(t, atErr, false)
	if atErr != nil {
		t.FailNow()
	}
	valueless(t, k)
	// after the block is abandoned, "v" and "}" become root keys; a root
	// key must open a brace, so both keep no value
	testo.EqualValues(t, len(vdf), 3)
	testo.EqualValues(t, vdf[1].Key, "v")
	testo.EqualValues(t, vdf[2].Key, "}")
}

// Text: nesting deeper than 100 levels overflows Valve's recursion guard.
// Valve returns from the nested RecursiveLoadFromBuffer immediately, leaving
// that key valueless, and parsing continues in the enclosing block
// (KeyValues.cpp RecursiveLoadFromBuffer).
func TestValveConformanceTextRecursionOverflow(t *testing.T) {
	src := strings.Repeat("\"a\" { ", 101) + "\"x\" \"v\"" + strings.Repeat(" }", 101)
	vdf, err := ReadText(strings.NewReader(src))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	testo.DeepEqual(t, collectSofts(vdf), []string{"recursion overflow", "missing {"})
	// the first 100 levels nest normally; x lands in the 100th block.
	// path is filled to its capacity of 100, so the appends below each
	// allocate a fresh slice and cannot alias the next call's argument
	path := make([]string, 0, 100)
	for i := 0; i < 100; i++ {
		path = append(path, "a")
	}
	x, atErr := vdf.At(append(path, "x")...)
	testo.Error(t, atErr, false)
	if atErr != nil {
		t.FailNow()
	}
	valueIs(t, x, "v")
	// the 101st "a" exists but is valueless: its brace was rejected
	overflowed, atErr := vdf.At(append(path, "a")...)
	testo.Error(t, atErr, false)
	if atErr != nil {
		t.FailNow()
	}
	valueless(t, overflowed)
}

// Text: a quoted empty token where a key name was expected is reported as
// "got empty keyname" and the block is abandoned without creating the key;
// the enclosing block carries on with the next token (KeyValues.cpp
// RecursiveLoadFromBuffer).
func TestValveConformanceTextEmptyKeyname(t *testing.T) {
	vdf, err := ReadText(strings.NewReader("\"p\" { \"\" \"v\" }"))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	testo.DeepEqual(t, collectSofts(vdf), []string{"got empty keyname", "missing {"})
	// no key is created for the empty token; the next token becomes a
	// root key
	_, atErr := vdf.At("v")
	testo.Error(t, atErr, false)
}

// Text: a conditional tag after a value re-evaluates acceptance, overwriting
// the leading tag's result like bAccepted is reassigned. A failed leading
// tag followed by a passing trailing tag therefore resurrects the node
// (KeyValues.cpp:2581-2591).
func TestValveConformanceTextTrailingConditionalResurrects(t *testing.T) {
	vdf, err := ReadText(strings.NewReader(
		"\"p\" { \"k\" [!$WIN32] \"v\" [$WIN32] }"), CondWin32)
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	testo.EqualValues(t, len(collectSofts(vdf)), 0)
	k, atErr := vdf.At("p", "k")
	testo.Error(t, atErr, false)
	if atErr != nil {
		t.FailNow()
	}
	valueIs(t, k, "v")
}

// Text: the same look-ahead prunes a node when the trailing tag fails, even
// though the value itself attached (KeyValues.cpp:2581-2591).
func TestValveConformanceTextTrailingConditionalPrunes(t *testing.T) {
	vdf, err := ReadText(strings.NewReader(
		"\"p\" { \"k\" \"v\" [!$WIN32] }"), CondWin32)
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	testo.EqualValues(t, len(collectSofts(vdf)), 0)
	_, atErr := vdf.At("p", "k")
	testo.EqualValues(t, atErr, ErrVdfKeyNotFound)
}

// Text: at a key position "{" is an ordinary key name — Valve's key-position
// check only looks for "}" (KeyValues.cpp RecursiveLoadFromBuffer). The
// look-ahead that spotted the brace is pushed back, so the brace becomes a
// key of the same block and parsing continues normally.
func TestValveConformanceTextOpenBraceAtKeyPosition(t *testing.T) {
	vdf, err := ReadText(strings.NewReader("p { b \"c\" { d }"))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	testo.EqualValues(t, len(collectSofts(vdf)), 0)
	b, atErr := vdf.At("p", "b")
	testo.Error(t, atErr, false)
	if atErr != nil {
		t.FailNow()
	}
	valueIs(t, b, "c")
	braced, atErr := vdf.At("p", "{")
	testo.Error(t, atErr, false)
	if atErr != nil {
		t.FailNow()
	}
	valueIs(t, braced, "d")
}

// Text: at the root level a key must be followed by "{". Valve reports
// "missing {" and keeps the key without a value; the value token is consumed
// and dropped (KeyValues.cpp LoadFromBuffer).
func TestValveConformanceTextRootKeyRequiresBrace(t *testing.T) {
	vdf, err := ReadText(strings.NewReader("\"p\" \"v\" \"w\""))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	testo.DeepEqual(t, collectSofts(vdf), []string{"missing {", "missing {"})
	for _, key := range []string{"p", "w"} {
		node, atErr := vdf.At(key)
		testo.Error(t, atErr, false)
		if atErr != nil {
			t.FailNow()
		}
		valueless(t, node)
	}
}

// Text: a stream that ends at a key position reports "got EOF instead of
// keyname" for every still-open block without failing the load
// (KeyValues.cpp RecursiveLoadFromBuffer).
func TestValveConformanceTextEOFAtKeyPosition(t *testing.T) {
	vdf, err := ReadText(strings.NewReader("\"p\" {"))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	testo.DeepEqual(t, collectSofts(vdf), []string{"got EOF instead of keyname"})
}

// Text: whitespace is what CUtlBuffer::EatWhiteSpace eats — the C-locale
// isspace set (space, \t, \n, \v, \f, \r). Unicode whitespace such as U+00A0
// is token content in Valve's byte-wise reader, so a NBSP between a key and
// its brace is an (unquoted) value token, not a separator.
func TestValveConformanceTextNBSPIsTokenContent(t *testing.T) {
	src := "\"p\"" + "\u00a0" + "{ \"a\" \"b\" }"
	vdf, err := ReadText(strings.NewReader(src))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	testo.DeepEqual(t, collectSofts(vdf), []string{"missing {", "missing {", "missing {"})
	// "p" is a root key whose value token was the NBSP itself; a root key
	// must open a brace, so the token was consumed and dropped
	p, atErr := vdf.At("p")
	testo.Error(t, atErr, false)
	if atErr != nil {
		t.FailNow()
	}
	valueless(t, p)
	// the brace and "b" become root keys of their own
	testo.EqualValues(t, len(vdf), 3)
	testo.EqualValues(t, vdf[1].Key, "{")
	testo.EqualValues(t, vdf[2].Key, "b")
}

// Text: LoadFromBuffer translates a UTF-16LE BOM file to UTF-8 before
// parsing (KeyValues.cpp:2407-2413); a big-endian BOM gets no such
// treatment.
func TestValveConformanceTextUtf16LeBom(t *testing.T) {
	var data []byte
	data = append(data, 0xFF, 0xFE)
	for _, r := range "\"k\" { \"a\" \"b\" }" {
		data = append(data, byte(r), 0)
	}
	vdf, err := ReadText(bytes.NewReader(data))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	b, atErr := vdf.At("k", "a")
	testo.Error(t, atErr, false)
	if atErr != nil {
		t.FailNow()
	}
	valueIs(t, b, "b")
}

// Text: the buffer is a C string — everything after the first NUL byte is
// never parsed (LoadFromBuffer's Q_strlen).
func TestValveConformanceTextNulTruncation(t *testing.T) {
	src := []byte("\"a\" { \"b\" \"1\" }\x00\"c\" \"2\"")
	vdf, err := ReadText(bytes.NewReader(src))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	b, atErr := vdf.At("a", "b")
	testo.Error(t, atErr, false)
	if atErr != nil {
		t.FailNow()
	}
	valueIs(t, b, "1")
	_, atErr = vdf.At("c")
	testo.EqualValues(t, atErr, ErrVdfKeyNotFound)
}

// Lookup: FindKey walks the peer chain and breaks at the FIRST symbol match,
// so with duplicate keys the first one wins (KeyValues.cpp:968-977).
func TestValveConformanceLookupFirstDuplicateWins(t *testing.T) {
	vdf, err := ReadText(strings.NewReader("\"p\" { \"k\" \"1\" \"k\" \"2\" }"))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	got, ok := vdf.Val("p", "k")
	testo.EqualValues(t, ok, true)
	testo.EqualValues(t, got, "1")
}

// Lookup: FindKey resolves names through the KeyValuesSystem symbol table,
// which hashes caselessly (HashStringCaseless) and compares with V_stricmp
// (KeyValues.cpp:300/306) — an ASCII-only, case-insensitive match. Non-ASCII
// bytes compare verbatim.
func TestValveConformanceLookupCaseInsensitive(t *testing.T) {
	vdf, err := ReadText(strings.NewReader("\"p\" { \"K\" \"1\" \"k\" \"2\" }"))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	got, ok := vdf.Val("p", "k")
	testo.EqualValues(t, ok, true)
	testo.EqualValues(t, got, "1")
	_, atErr := vdf.At("p", "kp")
	testo.EqualValues(t, atErr, ErrVdfKeyNotFound)

	uni, err := ReadText(strings.NewReader("\"p\" { \"Universe\" \"u\" }"))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	got, ok = uni.Val("p", "UNIVERSE")
	testo.EqualValues(t, ok, true)
	testo.EqualValues(t, got, "u")
}

// Lookup: FindKey returns the CURRENT node when asked for an empty name —
// "return the current key if a NULL subkey is asked for" (KeyValues.cpp
// FindKey). An empty final path part therefore yields the node reached so
// far, not a lookup failure. A mid-path empty part is still looked up like
// any other name and matches nothing.
func TestValveConformanceLookupEmptyPathPart(t *testing.T) {
	vdf, err := ReadText(strings.NewReader("\"p\" { \"k\" \"v\" }"))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	p, atErr := vdf.At("p", "")
	testo.Error(t, atErr, false)
	if atErr != nil {
		t.FailNow()
	}
	testo.EqualValues(t, p.Key, "p")
	testo.EqualValues(t, len(p.Values), 1)
	testo.EqualValues(t, p.Values[0].Key, "k")
	_, atErr = vdf.At("p", "", "k")
	testo.EqualValues(t, atErr, ErrVdfKeyNotFound)
}

// Write: WriteConvertedString escapes '"' as '\"' unconditionally, so the
// saved text is byte-for-byte what Valve's Save writes. Backslashes are
// written verbatim: Valve doubles them only in escape mode
// (m_bHasEscapeSequences), which this module does not implement. Re-parsing
// the saved text needs the reader's escape sequences — a raw reader ends the
// value at the escaped quote, exactly like Valve's own raw reader would.
func TestValveConformanceWriteEscapesQuotesLikeSave(t *testing.T) {
	val := "a\"b\\c"
	vdf := ValveDataFile{
		{Key: "p", Values: ValveDataFile{
			{Key: "k", Value: &val},
		}},
	}
	var buf bytes.Buffer
	testo.Error(t, WriteText(&buf, vdf, HumanReadable()...), false)
	// Valve's Save layout: tab indent, one key/value line per leaf
	want := "\"p\"\n{\n\t\"k\"\t\t\"a\\\"b\\c\"\n}\n"
	testo.EqualValues(t, buf.String(), want)
}

// Write: values without quotes or backslashes round-trip through
// WriteText/ReadText unchanged.
func TestValveConformanceWriteReadRoundTrip(t *testing.T) {
	mod := "mod"
	vdf := ValveDataFile{
		{Key: "p", Values: ValveDataFile{
			{Key: "k", Value: &mod},
		}},
	}
	var buf bytes.Buffer
	testo.Error(t, WriteText(&buf, vdf, HumanReadable()...), false)
	back, err := ReadText(bytes.NewReader(buf.Bytes()))
	testo.Error(t, err, false)
	if err != nil {
		t.FailNow()
	}
	got, ok := back.Val("p", "k")
	testo.EqualValues(t, ok, true)
	testo.EqualValues(t, got, "mod")
}
