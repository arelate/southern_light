package steam_vdf

import (
	"errors"
	"iter"
)

var ErrVdfKeyNotFound = errors.New("vdf key not found")

// KeyValues is a single VDF node. It carries two value representations:
// Value is the raw text form, while Type/TypedValue are the typed binary
// form. Both parsers populate the typed fields — text classifies the
// token like RecursiveLoadFromBuffer's typed-value block, binary reads
// them from the records — so a text-parsed tree round-trips through
// WriteBinary. Subtrees use Values and leave the value fields unset.
type KeyValues struct {
	Key        string
	Value      *string
	Type       BinaryType
	TypedValue any
	Values     ValveDataFile
	SoftErrors []string // non-fatal parse reports; see ValveDataFile.SoftErrors
}

// Conditional is a Valve platform tag: EvaluateConditional's "$WIN32"
// and friends. Tags are matched case-insensitively as substrings of the
// token, so the constant spellings are the canonical lowercase forms.
// Truth is caller-supplied: pass the flags that should resolve true to
// ReadText. $win32 is special — in Valve it resolves to IsPC ("WIN32
// really means IsPC"), so it stands for any desktop/PC build, not only
// Windows.
type Conditional string

const (
	CondWin32   Conditional = "$win32"
	CondWindows Conditional = "$windows"
	CondOsx     Conditional = "$osx"
	CondLinux   Conditional = "$linux"
	CondPosix   Conditional = "$posix"
	CondX360    Conditional = "$x360"
	CondDeck    Conditional = "$deck"
)

// conditionals is the order KeyValues.cpp EvaluateConditional checks
// tags — a token naming several flags resolves to the first match.
var conditionals = []Conditional{
	CondDeck, CondX360, CondWin32, CondWindows, CondOsx, CondLinux, CondPosix,
}

type ValveDataFile []*KeyValues

// SoftErrors enumerates the non-fatal reports collected while parsing:
// "recursion overflow", root-level "missing {", and per-block
// "got EOF instead of keyname". Valve routes these through its error
// stack (console spew, with the key chain as context) without failing
// the load, so they are attached to the node they relate to rather than
// returned as an error. Reports are yielded in post-order — a subtree's
// reports before the node's own — which reproduces Valve's report order:
// content reports happen while a block parses, end-of-stream reports
// last, and the innermost open block reads the EOF first. Reports on
// pruned subtrees are hoisted to the nearest surviving root; a report
// whose entire root chain was rejected has no carrier and is dropped.
func (vdf ValveDataFile) SoftErrors() iter.Seq[string] {
	return func(yield func(string) bool) {
		var walk func(nv *KeyValues) bool
		walk = func(nv *KeyValues) bool {
			for _, v := range nv.Values {
				if !walk(v) {
					return false
				}
			}
			for _, msg := range nv.SoftErrors {
				if !yield(msg) {
					return false
				}
			}
			return true
		}
		for _, kv := range vdf {
			if !walk(kv) {
				return
			}
		}
	}
}

// keyMatch mirrors KeyValues::FindKey's name comparison: names resolve
// through the KeyValuesSystem symbol table, which hashes caselessly
// (HashStringCaseless) and compares with V_stricmp — an ASCII-only,
// case-insensitive match. Non-ASCII bytes compare verbatim.
func keyMatch(key, name string) bool {
	if len(key) != len(name) {
		return false
	}
	for i := 0; i < len(key); i++ {
		a, b := key[i], name[i]
		if a >= 'A' && a <= 'Z' {
			a += 'a' - 'A'
		}
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if a != b {
			return false
		}
	}
	return true
}

// At walks nested keys. When duplicate keys exist the FIRST match wins,
// like Valve's KeyValues::FindKey, whose peer loop breaks at the first
// symbol match. Names match case-insensitively like FindKey's symbol
// comparison, and an empty final part returns the node reached so far,
// like FindKey's empty-name guard ("return the current key if a NULL
// subkey is asked for").
func (vdf ValveDataFile) At(pathParts ...string) (*KeyValues, error) {

	current := &KeyValues{Values: vdf}

	for i, part := range pathParts {

		// a mid-path empty part is still looked up like any other name
		// (and matches nothing); only a trailing empty part short-circuits
		if part == "" && i == len(pathParts)-1 {
			continue
		}

		found := false
		for _, kv := range current.Values {
			if keyMatch(kv.Key, part) {
				current = kv
				found = true
				break
			}
		}

		if !found {
			return nil, ErrVdfKeyNotFound
		}
	}

	return current, nil
}

func (vdf ValveDataFile) Val(pathParts ...string) (string, bool) {
	at, err := vdf.At(pathParts...)
	if errors.Is(err, ErrVdfKeyNotFound) {
		return "", false
	} else if err != nil {
		return "", false
	}

	switch at.Value {
	case nil:
		return "", false
	default:
		return *at.Value, true
	}
}
