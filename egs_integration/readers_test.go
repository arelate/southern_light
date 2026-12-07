package egs_integration

import (
	"bytes"
	"compress/zlib"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
	"unicode/utf16"

	"uuid"

	"github.com/boggydigital/testo"
)

// Inline test manifests, base64-encoded so the test data lives in this file.
// The v0 manifest carries metadata version 0 (no build id, no uninstall
// action) and file-list version 0 (no md5/sha256); the v2 manifest carries
// metadata version 2 (build id, uninstall action) and file-list version 2
// (md5 + sha256). Both have one chunk, one file and one part.
const (
	inlineV0Binary = "DMC+RCkAAADiAAAAZgAAAAHBu3LtTiX7RYFpXam+kNvMpZiyARIAAAB4nHNhAAIhEMEIxJxAXJJaXKKbWFDAwALkGOoZwAX1UitSGbABJ5h2FmYmRg52NlYebi5OAX4+3vf71t7DqgOiXoAhBcoJRnZAWmZOql5JRQkunWCFYEIGi51gFQIQk8AAAApWEB0="
	inlineV2Binary = "DMC+RCkAAABJAQAAnAAAAEDlGg9FjiCcob1hf+fmqsLny1PSARIAAAB4nMtgYGBgEgISDIxAzAnEJanFJbqJBQUMLECOoZ4BXFAvtSKVARsAKUgqzcxJ0c1MYeACckrzMvOKSxJzchhYgbzEonRDBieYFSzMTIwc7GysPNxcnAL8fLzv9629h9VUiHoBhhQoZxrIpTBHpmXmpOqVVJTg0gm2CkzIYLETrEIAqggNcIN9W1GiX5CTmJmH03xkv4MBAGJhHQM="
)

func decodeInline(t *testing.T, s string) []byte {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("decode inline manifest: %v", err)
	}
	return data
}

// --- synthetic binary manifest builder -------------------------------------
//
// Builds a minimal valid binary manifest with one chunk, one file (one part)
// and no custom fields, so the version gates and the part-record handling can
// be exercised in memory.

var testUUID [16]byte = [16]byte{
	0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08,
	0x09, 0x0A, 0x0B, 0x0C, 0x0D, 0x0E, 0x0F, 0x10,
}

func writeU32(b *bytes.Buffer, v uint32) {
	var buf [4]byte
	binary.LittleEndian.PutUint32(buf[:], v)
	b.Write(buf[:])
}

func writeU64(b *bytes.Buffer, v uint64) {
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], v)
	b.Write(buf[:])
}

// writeAsciiString writes a manifest string in the ASCII encoding: a positive
// length in bytes (including the 1-byte null terminator). An empty string is
// written as a length of 0.
func writeAsciiString(b *bytes.Buffer, s string) {
	if s == "" {
		writeU32(b, 0)
		return
	}
	writeU32(b, uint32(len(s)+1))
	b.WriteString(s)
	b.WriteByte(0)
}

// writeUtf16String writes a manifest string in the UTF-16-LE encoding: a
// negative length in characters (including the 2-byte null terminator).
func writeUtf16String(b *bytes.Buffer, s string) {
	units := utf16.Encode([]rune(s))
	neg := -(len(units) + 1)
	writeU32(b, uint32(neg))
	for _, u := range units {
		var buf [2]byte
		binary.LittleEndian.PutUint16(buf[:], u)
		b.Write(buf[:])
	}
	b.Write([]byte{0, 0})
}

// writeUuidValue writes a UUID in the on-disk encoding: four 32-bit groups,
// each stored with its bytes reversed.
func writeUuidValue(b *bytes.Buffer, u [16]byte) {
	for i := 0; i < 4; i++ {
		b.WriteByte(u[i*4+3])
		b.WriteByte(u[i*4+2])
		b.WriteByte(u[i*4+1])
		b.WriteByte(u[i*4+0])
	}
}

// finalizeSection rewrites the placeholder size field at the start of a
// section with the section's own byte length, including the size field.
func finalizeSection(data []byte) []byte {
	binary.LittleEndian.PutUint32(data[0:4], uint32(len(data)))
	return data
}

func buildMetadataSection(version uint8) []byte {
	var b bytes.Buffer
	writeU32(&b, 0) // placeholder size
	b.WriteByte(version)
	writeU32(&b, 18) // feature level
	b.WriteByte(0)   // is_file_data
	writeU32(&b, 1)  // app id
	writeAsciiString(&b, "test-app")
	writeAsciiString(&b, "1.0")
	writeAsciiString(&b, "test.exe")
	writeAsciiString(&b, "") // launch command
	writeU32(&b, 0)          // prereq ids count
	writeAsciiString(&b, "") // prereq name
	writeAsciiString(&b, "") // prereq path
	writeAsciiString(&b, "") // prereq args
	if version >= 1 {
		writeAsciiString(&b, "build-id")
	}
	if version >= 2 {
		writeAsciiString(&b, "uninstall")
		writeAsciiString(&b, "arg1")
	}
	return finalizeSection(b.Bytes())
}

func buildChunkSection() []byte {
	var b bytes.Buffer
	writeU32(&b, 0) // placeholder size
	b.WriteByte(0)  // version
	writeU32(&b, 1) // count
	writeUuidValue(&b, testUUID)
	writeU64(&b, 0xDEADBEEF)  // hash
	b.Write(make([]byte, 20)) // sha
	b.WriteByte(1)            // group
	writeU32(&b, 1<<20)       // window size
	writeU64(&b, 100)         // file size
	return finalizeSection(b.Bytes())
}

func buildFileSection(version uint8, partDataSize, partExtra uint32, filename string, utf16Filename bool) []byte {
	var b bytes.Buffer
	writeU32(&b, 0) // placeholder size
	b.WriteByte(version)
	writeU32(&b, 1) // count
	if utf16Filename {
		writeUtf16String(&b, filename)
	} else {
		writeAsciiString(&b, filename)
	}
	writeAsciiString(&b, "")  // symlink target
	b.Write(make([]byte, 20)) // file sha
	b.WriteByte(1)            // flags
	writeU32(&b, 0)           // install tags count
	writeU32(&b, 1)           // part count
	writeU32(&b, partDataSize)
	writeUuidValue(&b, testUUID)
	writeU32(&b, 0)    // offset
	writeU32(&b, 4096) // size
	if partExtra > 0 {
		b.Write(make([]byte, partExtra))
	}
	if version >= 1 {
		writeU32(&b, 1) // has md5
		b.Write(make([]byte, 16))
		writeAsciiString(&b, "text/plain")
	}
	if version >= 2 {
		b.Write(make([]byte, 32)) // sha256
	}
	return finalizeSection(b.Bytes())
}

func buildCustomSection() []byte {
	var b bytes.Buffer
	writeU32(&b, 0) // placeholder size
	b.WriteByte(0)  // version
	writeU32(&b, 0) // count
	return finalizeSection(b.Bytes())
}

// buildBinaryManifest assembles a minimal valid binary manifest with one
// chunk, one file (one part) and no custom fields. partDataSize is the
// declared size of the part record; partExtra is the number of extra bytes
// written after the standard 28-byte record.
func buildBinaryManifest(metaVersion, fmlVersion uint8, partDataSize, partExtra uint32) []byte {
	return buildBinaryManifestFilename(metaVersion, fmlVersion, partDataSize, partExtra, "file.txt", false)
}

func buildBinaryManifestFilename(metaVersion, fmlVersion uint8, partDataSize, partExtra uint32, filename string, utf16Filename bool) []byte {
	blob := make([]byte, 0, 1024)
	blob = append(blob, buildMetadataSection(metaVersion)...)
	blob = append(blob, buildChunkSection()...)
	blob = append(blob, buildFileSection(fmlVersion, partDataSize, partExtra, filename, utf16Filename)...)
	blob = append(blob, buildCustomSection()...)

	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write(blob)
	zw.Close()

	sum := sha1.Sum(blob)

	var buf bytes.Buffer
	buf.Write([]byte{0x0c, 0xc0, 0xbe, 0x44}) // magic 0x44BEC00C
	writeU32(&buf, 41)                        // header size
	writeU32(&buf, uint32(len(blob)))         // uncompressed size
	writeU32(&buf, uint32(comp.Len()))        // compressed size
	buf.Write(sum[:])
	buf.WriteByte(1) // storage compressed
	writeU32(&buf, 18)
	buf.Write(comp.Bytes())
	return buf.Bytes()
}

// --- unit tests -------------------------------------------------------------

func TestReadStringASCII(t *testing.T) {
	var buf bytes.Buffer
	writeAsciiString(&buf, "hello")
	got, err := readString(&buf)
	testo.Error(t, err, false)
	if err != nil {
		return
	}
	testo.EqualValues(t, got, "hello")
}

func TestReadStringEmpty(t *testing.T) {
	var buf bytes.Buffer
	writeU32(&buf, 0)
	got, err := readString(&buf)
	testo.Error(t, err, false)
	if err != nil {
		return
	}
	testo.EqualValues(t, got, "")
}

func TestReadStringUTF16(t *testing.T) {
	var buf bytes.Buffer
	neg := -6 // -6: 6 chars including the 2-byte terminator
	writeU32(&buf, uint32(neg))
	for _, c := range []uint16{0x0068, 0x00E9, 0x006C, 0x006C, 0x006F, 0x0000} {
		var b [2]byte
		binary.LittleEndian.PutUint16(b[:], c)
		buf.Write(b[:])
	}
	got, err := readString(&buf)
	testo.Error(t, err, false)
	if err != nil {
		return
	}
	testo.EqualValues(t, got, "héllo")
}

func TestReadStringASCIITooLong(t *testing.T) {
	var buf bytes.Buffer
	writeU32(&buf, 1<<20+1)
	_, err := readString(&buf)
	testo.Error(t, err, true)
}

func TestReadStringUTF16TooLong(t *testing.T) {
	var buf bytes.Buffer
	neg := -(1<<19 + 1) // char count above the byte bound
	writeU32(&buf, uint32(neg))
	_, err := readString(&buf)
	testo.Error(t, err, true)
}

func TestReadStringsSlice(t *testing.T) {
	var buf bytes.Buffer
	writeU32(&buf, 2)
	writeAsciiString(&buf, "a")
	writeAsciiString(&buf, "b")
	got, err := readStringsSlice(&buf)
	testo.Error(t, err, false)
	if err != nil {
		return
	}
	testo.DeepEqual(t, got, []string{"a", "b"})
}

func TestReadUuid(t *testing.T) {
	var buf bytes.Buffer
	writeUuidValue(&buf, testUUID)
	got, err := readUuid(&buf)
	testo.Error(t, err, false)
	if err != nil {
		return
	}
	testo.EqualValues(t, got, uuid.UUID(testUUID))
}

func TestParseJsonInt(t *testing.T) {
	num, err := parseJsonInt("013000000000")
	testo.Error(t, err, false)
	if err != nil {
		return
	}
	testo.EqualValues(t, num.Uint64(), uint64(13))

	_, err = parseJsonInt("0")
	testo.Error(t, err, true)

	_, err = parseJsonInt("999")
	testo.Error(t, err, true)

	num, err = parseJsonInt("003002001")
	testo.Error(t, err, false)
	if err != nil {
		return
	}
	testo.EqualValues(t, num.Uint64(), uint64(0x010203))
}

func TestParseJsonHash(t *testing.T) {
	h, err := parseJsonHash("003002001")
	testo.Error(t, err, false)
	if err != nil {
		return
	}
	testo.EqualValues(t, len(h), 20)
	testo.EqualValues(t, h[0], uint8(3))
	testo.EqualValues(t, h[1], uint8(2))
	testo.EqualValues(t, h[2], uint8(1))
	testo.EqualValues(t, h[3], uint8(0))
}

func TestChunkDir(t *testing.T) {
	cases := []struct {
		featureLevel uint32
		want         string
	}{
		{2, "Chunks"},
		{3, "ChunksV2"},
		{6, "ChunksV3"},
		{15, "ChunksV4"},
		{21, "ChunksV4"},
		{22, "ChunksV5"},
	}
	for _, c := range cases {
		testo.EqualValues(t, chunkDir(c.featureLevel), c.want)
	}
}

func TestUuidString(t *testing.T) {
	u, err := uuid.Parse("cc424fa040fe2e70f85d90a482cfc5b4")
	testo.Error(t, err, false)
	if err != nil {
		return
	}
	testo.EqualValues(t, uuidString(u), "CC424FA040FE2E70F85D90A482CFC5B4")
}

// --- inline manifest tests --------------------------------------------------

func TestInlineV0Binary(t *testing.T) {
	data := decodeInline(t, inlineV0Binary)
	m, err := ReadManifest(bytes.NewReader(data))
	testo.Error(t, err, false)
	if err != nil {
		return
	}
	testo.EqualValues(t, m.Metadata.Version, uint8(0))
	testo.EqualValues(t, m.Metadata.BuildId, "")
	testo.EqualValues(t, m.Metadata.UninstallActionPath, "")
	testo.EqualValues(t, m.Metadata.UninstallActionArgs, "")
	testo.EqualValues(t, m.Metadata.AppName, "test-app")
	testo.EqualValues(t, m.Metadata.BuildVersion, "1.0")
	testo.EqualValues(t, m.Metadata.LaunchExe, "test.exe")
	testo.EqualValues(t, m.ChunkList.Count, uint32(1))
	testo.EqualValues(t, m.FileList.Count, uint32(1))
	testo.EqualValues(t, m.CustomFields.Count, uint32(0))
	first := m.FileList.List[0]
	testo.EqualValues(t, first.Filename, "file.txt")
	testo.EqualValues(t, first.Size, uint64(4096))
	testo.EqualValues(t, len(first.Parts), 1)
	testo.Nil(t, first.HashMd5, true)
	testo.Nil(t, first.HashSha256, true)
}

func TestInlineV2Binary(t *testing.T) {
	data := decodeInline(t, inlineV2Binary)
	m, err := ReadManifest(bytes.NewReader(data))
	testo.Error(t, err, false)
	if err != nil {
		return
	}
	testo.EqualValues(t, m.Metadata.Version, uint8(2))
	testo.EqualValues(t, m.Metadata.BuildId, "build-id")
	testo.EqualValues(t, m.Metadata.UninstallActionPath, "uninstall")
	testo.EqualValues(t, m.Metadata.UninstallActionArgs, "arg1")
	testo.EqualValues(t, m.Metadata.AppName, "test-app")
	testo.EqualValues(t, m.Metadata.BuildVersion, "1.0")
	testo.EqualValues(t, m.Metadata.LaunchExe, "test.exe")
	testo.EqualValues(t, m.ChunkList.Count, uint32(1))
	testo.EqualValues(t, m.FileList.Count, uint32(1))
	testo.EqualValues(t, m.CustomFields.Count, uint32(0))

	first := m.FileList.List[0]
	testo.EqualValues(t, first.Filename, "file.txt")
	testo.EqualValues(t, first.Size, uint64(4096))
	testo.EqualValues(t, len(first.Parts), 1)
	testo.Nil(t, first.HashMd5, false)
	testo.EqualValues(t, len(first.HashMd5), 16)
	testo.EqualValues(t, first.MimeType, "text/plain")
	testo.Nil(t, first.HashSha256, false)
	testo.EqualValues(t, len(first.HashSha256), 32)
}

// --- synthetic manifest tests ------------------------------------------------

func TestSyntheticManifestV0(t *testing.T) {
	data := buildBinaryManifest(0, 0, 28, 0)
	m, err := ReadManifest(bytes.NewReader(data))
	testo.Error(t, err, false)
	if err != nil {
		return
	}
	testo.EqualValues(t, m.Metadata.Version, uint8(0))
	testo.EqualValues(t, m.Metadata.BuildId, "")
	testo.Nil(t, m.FileList.List[0].HashMd5, true)
	testo.Nil(t, m.FileList.List[0].HashSha256, true)
}

func TestSyntheticManifestV1(t *testing.T) {
	data := buildBinaryManifest(1, 1, 28, 0)
	m, err := ReadManifest(bytes.NewReader(data))
	testo.Error(t, err, false)
	if err != nil {
		return
	}
	testo.EqualValues(t, m.Metadata.Version, uint8(1))
	testo.EqualValues(t, m.Metadata.BuildId, "build-id")
	testo.EqualValues(t, m.Metadata.UninstallActionPath, "")
	testo.EqualValues(t, m.Metadata.UninstallActionArgs, "")
	testo.EqualValues(t, m.Metadata.AppName, "test-app")
	testo.EqualValues(t, m.Metadata.AppId, uint32(1))
	testo.EqualValues(t, m.Metadata.FeatureLevel, uint32(18))
	testo.EqualValues(t, m.ChunkList.Count, uint32(1))
	testo.EqualValues(t, m.ChunkList.Chunks[0].WindowSize, uint32(1<<20))
	testo.EqualValues(t, m.ChunkList.Chunks[0].FileSize, uint64(100))
	testo.EqualValues(t, m.ChunkList.Lookup[uuid.UUID(testUUID)], uint32(0))
	testo.EqualValues(t, m.FileList.Count, uint32(1))
	file := m.FileList.List[0]
	testo.EqualValues(t, file.Filename, "file.txt")
	testo.EqualValues(t, len(file.ShaHash), 20)
	testo.EqualValues(t, file.ShaHash[0], uint8(0))
	testo.EqualValues(t, file.Size, uint64(4096))
	testo.EqualValues(t, len(file.Parts), 1)
	testo.EqualValues(t, file.Parts[0].DataSize, uint32(28))
	testo.EqualValues(t, file.Parts[0].ChunkUuid, uuid.UUID(testUUID))
	testo.EqualValues(t, file.Parts[0].Offset, uint32(0))
	testo.EqualValues(t, file.Parts[0].Size, uint32(4096))
	testo.Nil(t, file.HashMd5, false)
	testo.EqualValues(t, len(file.HashMd5), 16)
	testo.EqualValues(t, file.MimeType, "text/plain")
	testo.Nil(t, file.HashSha256, true)
	testo.Nil(t, m.CustomFields, false)
	testo.EqualValues(t, m.CustomFields.Count, uint32(0))
}

func TestSyntheticManifestV2(t *testing.T) {
	data := buildBinaryManifest(2, 2, 28, 0)
	m, err := ReadManifest(bytes.NewReader(data))
	testo.Error(t, err, false)
	if err != nil {
		return
	}
	testo.EqualValues(t, m.Metadata.UninstallActionPath, "uninstall")
	testo.EqualValues(t, m.Metadata.UninstallActionArgs, "arg1")
	testo.Nil(t, m.FileList.List[0].HashSha256, false)
	testo.EqualValues(t, len(m.FileList.List[0].HashSha256), 32)
}

func TestSyntheticUTF16Filename(t *testing.T) {
	data := buildBinaryManifestFilename(1, 1, 28, 0, "テスト.txt", true)
	m, err := ReadManifest(bytes.NewReader(data))
	testo.Error(t, err, false)
	if err != nil {
		return
	}
	testo.EqualValues(t, m.FileList.List[0].Filename, "テスト.txt")
}

func TestSyntheticPartDataSizeExtra(t *testing.T) {
	data := buildBinaryManifest(1, 1, 32, 4)
	m, err := ReadManifest(bytes.NewReader(data))
	testo.Error(t, err, false)
	if err != nil {
		return
	}
	part := m.FileList.List[0].Parts[0]
	testo.EqualValues(t, part.DataSize, uint32(32))
	testo.EqualValues(t, m.FileList.List[0].Size, uint64(4096))
}

func TestSyntheticPartTooSmall(t *testing.T) {
	data := buildBinaryManifest(1, 1, 27, 0)
	_, err := ReadManifest(bytes.NewReader(data))
	testo.Error(t, err, true)
}

func TestSyntheticSha1Mismatch(t *testing.T) {
	data := buildBinaryManifest(1, 1, 28, 0)
	data[20] ^= 0xff // corrupt the sha1 stored in the header
	_, err := ReadManifest(bytes.NewReader(data))
	testo.Error(t, err, true)
	if err != nil {
		testo.EqualValues(t, strings.Contains(err.Error(), "sha1"), true)
	}
}

func TestSyntheticSizeMismatch(t *testing.T) {
	data := buildBinaryManifest(1, 1, 28, 0)
	binary.LittleEndian.PutUint32(data[8:12], uint32(len(data))) // wrong uncompressed size
	_, err := ReadManifest(bytes.NewReader(data))
	testo.Error(t, err, true)
	if err != nil {
		testo.EqualValues(t, strings.Contains(err.Error(), "size mismatch"), true)
	}
}

// --- inline JSON manifest test ----------------------------------------------

func TestInlineJSON(t *testing.T) {
	jsonData := `{
  "ManifestFileVersion": "001",
  "bIsFileData": false,
  "AppID": "001",
  "AppNameString": "test-app",
  "BuildVersionString": "1.0",
  "LaunchExeString": "test.exe",
  "LaunchCommand": "",
  "PrereqIds": ["EOS"],
  "PrereqName": "EOS Installation",
  "PrereqPath": "path",
  "PrereqArgs": "",
  "FileManifestList": [{
    "Filename": "file.txt",
    "FileHash": "003002001",
    "bIsReadOnly": true,
    "bIsCompressed": false,
    "bIsUnixExecutable": true,
    "FileChunkParts": [{
      "Guid": "CC424FA040FE2E70F85D90A482CFC5B4",
      "Offset": "000",
      "Size": "000000016000"
    }]
  }],
  "ChunkHashList": {},
  "ChunkShaList": {},
  "DataGroupList": {},
  "ChunkFilesizeList": {},
  "CustomFields": {"key": "value"}
}`
	m, err := ReadManifest(bytes.NewReader([]byte(jsonData)))
	testo.Error(t, err, false)
	if err != nil {
		return
	}
	testo.Nil(t, m.Header, true)
	testo.EqualValues(t, m.Metadata.FeatureLevel, uint32(1))
	testo.EqualValues(t, m.Metadata.AppId, uint32(1))
	testo.EqualValues(t, m.Metadata.AppName, "test-app")
	testo.EqualValues(t, m.Metadata.BuildVersion, "1.0")
	testo.EqualValues(t, m.Metadata.LaunchExe, "test.exe")
	testo.EqualValues(t, m.Metadata.LaunchCommand, "")
	testo.DeepEqual(t, m.Metadata.PrereqIds, []string{"EOS"})
	testo.EqualValues(t, m.Metadata.PrereqName, "EOS Installation")
	testo.EqualValues(t, m.Metadata.PrereqPath, "path")
	testo.EqualValues(t, m.Metadata.PrereqArgs, "")
	testo.EqualValues(t, m.Metadata.BuildId, "")
	testo.EqualValues(t, m.Metadata.Version, uint8(0))
	testo.EqualValues(t, m.Metadata.IsFileData, false)
	testo.EqualValues(t, m.FileList.Count, uint32(1))
	testo.EqualValues(t, m.ChunkList.Count, uint32(1))
	testo.Nil(t, m.CustomFields, false)
	testo.EqualValues(t, m.CustomFields.Count, uint32(1))
	testo.EqualValues(t, m.CustomFields.Fields["key"], "value")

	file := m.FileList.List[0]
	testo.EqualValues(t, file.Filename, "file.txt")
	testo.EqualValues(t, len(file.ShaHash), 20)
	testo.EqualValues(t, file.ShaHash[0], uint8(3))
	testo.EqualValues(t, file.Flags, uint8(5)) // read-only (1) + executable (4)
	testo.EqualValues(t, file.Size, uint64(1048576))
	testo.EqualValues(t, len(file.Parts), 1)
	part := file.Parts[0]
	wantUuid, err := uuid.Parse("CC424FA040FE2E70F85D90A482CFC5B4")
	testo.Error(t, err, false)
	if err != nil {
		return
	}
	testo.EqualValues(t, part.ChunkUuid, wantUuid)
	testo.EqualValues(t, part.Offset, uint32(0))
	testo.EqualValues(t, part.Size, uint32(1048576))
	testo.EqualValues(t, part.Chunk.WindowSize, uint32(1<<20))
	testo.Nil(t, file.HashSha256, true)
}
