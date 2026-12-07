package egs_integration

import (
	"encoding/hex"
	"errors"
	"math/big"
	"strconv"
	"strings"

	"uuid"
)

const hashLen = 20

// JsonManifest is the wire format of a JSON manifest. Numeric fields
// (versions, ids, hashes, sizes, offsets) are encoded as decimal strings of
// 3-digit little-endian groups, one group per byte; ChunkShaList values are
// hex strings; Guid values are 32 hex characters.
type JsonManifest struct {
	ManifestFileVersion string   `json:"ManifestFileVersion"`
	IsFileData          bool     `json:"bIsFileData"`
	AppId               string   `json:"AppID"`
	AppName             string   `json:"AppNameString"`
	BuildVersion        string   `json:"BuildVersionString"`
	LaunchExe           string   `json:"LaunchExeString"`
	LaunchCommand       string   `json:"LaunchCommand"`
	PrereqIds           []string `json:"PrereqIds"`
	PrereqName          string   `json:"PrereqName"`
	PrereqPath          string   `json:"PrereqPath"`
	PrereqArgs          string   `json:"PrereqArgs"`
	FileManifestList    []struct {
		Filename         string `json:"Filename"`
		ShaHash          string `json:"FileHash"`
		IsReadOnly       bool   `json:"bIsReadOnly"`
		IsCompressed     bool   `json:"bIsCompressed"`
		IsUnixExecutable bool   `json:"bIsUnixExecutable"`
		FileChunkParts   []struct {
			ChunkUuid string `json:"Guid"`
			Offset    string `json:"Offset"`
			Size      string `json:"Size"`
		} `json:"FileChunkParts"`
	} `json:"FileManifestList"`
	ChunkHashList     map[string]string `json:"ChunkHashList"`
	ChunkShaList      map[string]string `json:"ChunkShaList"`
	DataGroupList     map[string]string `json:"DataGroupList"`
	ChunkFilesizeList map[string]string `json:"ChunkFilesizeList"`
	CustomFields      map[string]string `json:"CustomFields"`
}

// parseJsonInt decodes a value encoded as little-endian sequences of 3-digit
// decimal groups, one group per byte; e.g. "013000000000" decodes to 13.
func parseJsonInt(inStr string) (*big.Int, error) {

	// a truncated trailing group would otherwise slice out of range and panic
	if len(inStr)%3 != 0 {
		return nil, errors.New("json int must be encoded in groups of 3 digits")
	}

	num := big.NewInt(0)
	shift := uint(0)
	for i := 0; i < len(inStr); i += 3 {
		val, err := strconv.ParseInt(inStr[i:i+3], 10, 64)
		if err != nil {
			return nil, err
		}
		if val < 0 || val > 255 {
			return nil, errors.New("json int group must be in [0, 255] range")
		}
		num.Add(num, new(big.Int).Lsh(big.NewInt(val), shift))
		shift += 8
	}
	return num, nil
}

// parseJsonHash decodes the JSON hash encoding (decimal 3-digit little-endian
// groups) into a fixed-length byte array.
func parseJsonHash(hash string) ([]byte, error) {

	num, err := parseJsonInt(hash)
	if err != nil {
		return nil, err
	}

	result := make([]byte, hashLen)
	bytes := num.Bytes()

	for i := range bytes {
		result[i] = bytes[len(bytes)-1-i]
	}

	return result, nil
}

func (jm *JsonManifest) Manifest() (*Manifest, error) {

	manifest := new(Manifest)

	var err error

	if manifest.Metadata, err = jm.metadata(); err != nil {
		return nil, err
	}

	if manifest.FileList, err = jm.filelist(); err != nil {
		return nil, err
	}

	if manifest.ChunkList, err = jm.chunklist(manifest.FileList); err != nil {
		return nil, err
	}

	manifest.CustomFields = jm.customFields()

	return manifest, nil
}

// metadata converts the JSON metadata into the shared Metadata struct.
// ManifestFileVersion maps to FeatureLevel; the meta data Version stays 0
// because the JSON format does not carry one.
func (jm *JsonManifest) metadata() (*Metadata, error) {

	var err error

	var fml *big.Int
	if fml, err = parseJsonInt(jm.ManifestFileVersion); err != nil {
		return nil, err
	}

	var appId *big.Int
	if appId, err = parseJsonInt(jm.AppId); err != nil {
		return nil, err
	}

	return new(Metadata{
		FeatureLevel:  uint32(fml.Uint64()),
		IsFileData:    jm.IsFileData,
		AppId:         uint32(appId.Uint64()),
		AppName:       jm.AppName,
		BuildVersion:  jm.BuildVersion,
		LaunchExe:     jm.LaunchExe,
		LaunchCommand: jm.LaunchCommand,
		PrereqIds:     jm.PrereqIds,
		PrereqName:    jm.PrereqName,
		PrereqPath:    jm.PrereqPath,
		PrereqArgs:    jm.PrereqArgs,
	}), nil
}

// filelist converts the JSON file list into the shared FileList. The flag
// bits match the binary format: 1=read-only, 2=compressed, 4=executable.
// The JSON format does not carry SymlinkTarget, InstallTags or part DataSize,
// so those are left unset; the window size of every JSON chunk is 1 MiB.
func (jm *JsonManifest) filelist() (*FileList, error) {
	filelist := new(FileList)

	filelist.Count = uint32(len(jm.FileManifestList))

	for _, fml := range jm.FileManifestList {

		shaHash, err := parseJsonHash(fml.ShaHash)
		if err != nil {
			return nil, err
		}

		var flags uint8
		if fml.IsReadOnly {
			flags |= 1
		}
		if fml.IsCompressed {
			flags |= 1 << 1
		}
		if fml.IsUnixExecutable {
			flags |= 1 << 2
		}

		file := File{
			Filename: fml.Filename,
			ShaHash:  shaHash,
			Flags:    flags,
		}

		for _, fcp := range fml.FileChunkParts {
			var partUuid uuid.UUID
			partUuid, err = uuid.Parse(fcp.ChunkUuid)
			if err != nil {
				return nil, err
			}

			var partOffset *big.Int
			partOffset, err = parseJsonInt(fcp.Offset)
			if err != nil {
				return nil, err
			}

			var partSize *big.Int
			partSize, err = parseJsonInt(fcp.Size)
			if err != nil {
				return nil, err
			}

			part := ChunkPart{
				ChunkUuid: partUuid,
				Offset:    uint32(partOffset.Uint64()),
				Size:      uint32(partSize.Uint64()),
				Chunk: new(Chunk{
					Uuid:       partUuid,
					WindowSize: 1 << 20,
				}),
			}

			file.Parts = append(file.Parts, part)
		}

		filelist.List = append(filelist.List, file)
	}

	return filelist, nil
}

// chunklist reconstructs the shared ChunkList. The JSON format does not
// carry a chunk list; it is rebuilt from the parts, deduplicated by chunk
// UUID (a chunk can be referenced by several parts of several files). Group,
// Hash, ShaHash and FileSize are filled from the per-chunk lookup maps.
// File.Size is the sum of its part sizes (uncompressed).
func (jm *JsonManifest) chunklist(filelist *FileList) (*ChunkList, error) {
	chunklist := new(ChunkList{
		Lookup: make(map[uuid.UUID]uint32),
	})

	var index uint32

	for ii, file := range filelist.List {
		for _, part := range file.Parts {

			chunkUuid := uuidString(part.Chunk.Uuid)

			if groupStr, ok := jm.DataGroupList[chunkUuid]; ok {
				if groupInt, err := parseJsonInt(groupStr); err == nil {
					part.Chunk.Group = uint8(groupInt.Uint64())
				} else {
					return nil, err
				}
			}

			if hashStr, ok := jm.ChunkHashList[chunkUuid]; ok {
				if hashInt, err := parseJsonInt(hashStr); err == nil {
					part.Chunk.Hash = hashInt.Uint64()
				} else {
					return nil, err
				}
			}

			if shaHashStr, ok := jm.ChunkShaList[chunkUuid]; ok {

				if shaHash, err := hex.DecodeString(shaHashStr); err == nil {
					part.Chunk.ShaHash = shaHash
				} else {
					return nil, err
				}
			}

			if fileSizeStr, ok := jm.ChunkFilesizeList[chunkUuid]; ok {
				if fileSize, err := parseJsonInt(fileSizeStr); err == nil {
					part.Chunk.FileSize = fileSize.Uint64()
				} else {
					return nil, err
				}
			}

			if _, ok := chunklist.Lookup[part.ChunkUuid]; !ok {
				chunklist.Chunks = append(chunklist.Chunks, part.Chunk)
				chunklist.Lookup[part.ChunkUuid] = index
				index++
			}

			filelist.List[ii].Size += uint64(part.Size)
		}
	}

	chunklist.Count = uint32(len(chunklist.Chunks))

	return chunklist, nil
}

// uuidString formats a UUID the way the JSON lookup maps are keyed:
// uppercase, no dashes.
func uuidString(u uuid.UUID) string {

	us := u.String()
	us = strings.ToUpper(us)
	us = strings.Replace(us, "-", "", -1)
	return us
}

func (jm *JsonManifest) customFields() *CustomFields {
	return new(CustomFields{
		Count:  uint32(len(jm.CustomFields)),
		Fields: jm.CustomFields,
	})
}
