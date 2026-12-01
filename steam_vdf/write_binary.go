package steam_vdf

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"slices"
	"unicode/utf16"
)

// writeBinaryString mirrors KVPacker PutString: the raw bytes verbatim
// followed by a NUL. Steam TYPE_STRING values are UTF-8 byte strings.
func (kv *KeyValues) writeBinaryString(w io.Writer, s string) error {
	if _, err := io.WriteString(w, s); err != nil {
		return err
	}
	if err := binary.Write(w, binary.LittleEndian, byte(BinaryTypeNone)); err != nil {
		return err
	}
	return nil
}

// writeBinaryWString mirrors KVPacker: a uint16
// code-unit count followed by that many UTF-16LE code units, no terminator.
func (kv *KeyValues) writeBinaryWString(w io.Writer, s string) error {
	units := utf16.Encode([]rune(s))
	if len(units) > 0xFFFF {
		return errors.New("vdf binary wstring value exceeds 65535 code units")
	}
	if err := binary.Write(w, binary.LittleEndian, uint16(len(units))); err != nil {
		return err
	}
	for _, u := range units {
		if err := binary.Write(w, binary.LittleEndian, u); err != nil {
			return err
		}
	}
	return nil
}

func (kv *KeyValues) WriteBinary(w io.Writer) error {

	if err := binary.Write(w, binary.LittleEndian, kv.Type); err != nil {
		return err
	}

	if err := kv.writeBinaryString(w, kv.Key); err != nil {
		return err
	}

	if kv.TypedValue != nil {
		switch kv.Type {
		case BinaryTypeString:
			if err := kv.writeBinaryString(w, kv.TypedValue.(string)); err != nil {
				return err
			}
		case BinaryTypeWString:
			if err := kv.writeBinaryWString(w, kv.TypedValue.(string)); err != nil {
				return err
			}
		case BinaryTypePtr:
			// CUtlBuffer PutPtr writes sizeof(void*) bytes (8 on 64-bit).
			var p uint64
			switch v := kv.TypedValue.(type) {
			case uint64:
				p = v
			case uint32:
				p = uint64(v)
			default:
				return errors.New("vdf binary ptr value must be an integer")
			}
			if err := binary.Write(w, binary.LittleEndian, p); err != nil {
				return err
			}
		default:
			if err := binary.Write(w, binary.LittleEndian, kv.TypedValue); err != nil {
				return err
			}
		}
	}

	for _, val := range kv.Values {
		if err := val.WriteBinary(w); err != nil {
			return err
		}
	}

	if kv.Type == BinaryTypeNone {
		if err := binary.Write(w, binary.LittleEndian, BinaryTypeNullMarker); err != nil {
			return err
		}
	}

	return nil
}

func WriteBinary(writer io.Writer, vdf ValveDataFile) error {
	for _, kv := range vdf {
		if err := kv.WriteBinary(writer); err != nil {
			return err
		}
	}

	// write top level null marker
	return binary.Write(writer, binary.LittleEndian, BinaryTypeNullMarker)
}

func CreateBinary(dstPath string, vdf ValveDataFile, wo ...VdfWriteOptions) error {

	if slices.Contains(wo, VdfBackupExisting) {
		if _, err := os.Stat(dstPath); err == nil {
			if err = backup(dstPath); err != nil {
				return err
			}
		}
	}

	vdfFile, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer vdfFile.Close()

	return WriteBinary(vdfFile, vdf)
}
