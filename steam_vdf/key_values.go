package steam_vdf

import (
	"errors"
)

var ErrVdfKeyNotFound = errors.New("vdf key not found")

// KeyValues is a single VDF node. It carries two value representations:
// Value is the raw text form (populated when parsing text), while
// Type/TypedValue are the typed binary form (populated when parsing
// binary). Subtrees use Values and leave the value fields unset. A node
// parsed from text therefore cannot be written back losslessly with
// WriteBinary unless the typed fields are populated first.
type KeyValues struct {
	Key        string
	Value      *string
	Type       BinaryType
	TypedValue any
	Values     ValveDataFile
}

type ValveDataFile []*KeyValues

// At walks nested keys. When duplicate keys exist the LAST match wins,
// which differs from Valve's KeyValues::FindKey, which returns the first.
func (vdf ValveDataFile) At(pathParts ...string) (*KeyValues, error) {

	current := new(KeyValues{Values: vdf})

	for _, part := range pathParts {

		found := false
		for _, kv := range current.Values {
			if kv.Key == part {
				current = kv
				found = true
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
