package egs_integration

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"

	"uuid"

	"github.com/arelate/southern_light/vangogh_integration"
	"github.com/boggydigital/kevlar"
	"github.com/boggydigital/nod"
)

const manifestMagic uint32 = 0x44BEC00C

const ManifestExt = ".manifest"

const (
	StorageUncompressed uint8 = 0x00
	StorageCompressed   uint8 = 0x01
	StorageEncrypted    uint8 = 0x02
)

// Manifest is the parsed form of a manifest, whether binary or JSON. The
// top-level sections are Header, Metadata, ChunkList, FileList and
// CustomFields; chunk and file details live in the list structs.
type Manifest struct {
	Header       *Header
	Metadata     *Metadata
	ChunkList    *ChunkList
	FileList     *FileList
	CustomFields *CustomFields
}

// Header carries the manifest's fixed-size preamble. Size is the header's
// own byte length (lets the reader skip newer extensions); ShaHash is the
// SHA-1 of the uncompressed section payload.
type Header struct {
	Size             uint32
	SizeUncompressed uint32
	SizeCompressed   uint32
	ShaHash          []byte
	Storage          uint8
	FeatureLevel     uint32
}

// Metadata holds app metadata. Version is the data version: BuildId exists
// for version >= 1 and the uninstall action strings for version >= 2.
type Metadata struct {
	Size                uint32
	Version             uint8
	FeatureLevel        uint32
	IsFileData          bool
	AppId               uint32
	AppName             string
	BuildVersion        string
	LaunchExe           string
	LaunchCommand       string
	PrereqIds           []string
	PrereqName          string
	PrereqPath          string
	PrereqArgs          string
	BuildId             string
	UninstallActionPath string
	UninstallActionArgs string
}

// ChunkList holds all chunks. Lookup maps a chunk UUID to its index in Chunks.
type ChunkList struct {
	Size    uint32
	Version uint8
	Count   uint32
	Chunks  []*Chunk
	Lookup  map[uuid.UUID]uint32
}

// Chunk is one downloadable unit of data. WindowSize is the uncompressed
// size of one chunk; FileSize is the compressed size that is downloaded.
type Chunk struct {
	Uuid       uuid.UUID
	Hash       uint64
	ShaHash    []byte
	Group      uint8
	WindowSize uint32
	FileSize   uint64
}

// chunkDir picks the storage directory based on the manifest feature level.
func chunkDir(featureLevel uint32) string {
	if featureLevel >= 22 {
		return "ChunksV5"
	} else if featureLevel >= 15 {
		return "ChunksV4"
	} else if featureLevel >= 6 {
		return "ChunksV3"
	} else if featureLevel >= 3 {
		return "ChunksV2"
	}
	return "Chunks"
}

// Path builds the on-disk storage path for the chunk.
func (chk *Chunk) Path(featureLevel uint32) string {
	base := fmt.Sprintf("%02d/%016X_%X.chunk", chk.Group, chk.Hash, chk.Uuid[:])
	return filepath.Join(chunkDir(featureLevel), base)
}

// FileList holds all files. Size is the section's own byte length.
type FileList struct {
	Size    uint32
	Version uint8
	Count   uint32
	List    []File
}

// File is one installable file. Flags uses bits 1=read-only, 2=compressed,
// 4=executable. Size is the uncompressed total (sum of part sizes). HashMd5
// and MimeType exist when the file list version is >= 1; HashSha256 when it
// is >= 2.
type File struct {
	Filename      string
	SymlinkTarget string
	ShaHash       []byte
	Flags         uint8
	InstallTags   []string
	Size          uint64
	Parts         []ChunkPart
	HashMd5       []byte
	MimeType      string
	HashSha256    []byte
}

// ChunkPart is one piece of a file, stored inside a single chunk. DataSize
// is the full size of the part record (28 bytes minimum: size + guid +
// offset + size). Offset and Size locate the piece within the chunk's
// uncompressed window.
type ChunkPart struct {
	DataSize  uint32
	ChunkUuid uuid.UUID
	Offset    uint32
	Size      uint32
	Chunk     *Chunk
}

// CustomFields stores the manifest's optional key/value metadata; keys are
// stored first, then values.
type CustomFields struct {
	Size    uint32
	Version uint8
	Count   uint32
	Fields  map[string]string
}

func GetManifest(appName string, gameManifest *GameManifest, operatingSystem vangogh_integration.OperatingSystem, force bool) (*Manifest, error) {

	egma := nod.Begin("getting EGS manifest...")
	defer egma.Done()

	manifestsDir := vangogh_integration.AbsProductTypeDir(vangogh_integration.EgsManifests)

	kvManifests, err := kevlar.New(manifestsDir, ManifestExt)
	if err != nil {
		return nil, err
	}

	osAppNameKey := fmt.Sprintf("%s-%s", appName, operatingSystem)

	has, err := kvManifests.Has(osAppNameKey)
	if err != nil {
		return nil, err
	}

	if !has || force {
		if err = FetchManifests(osAppNameKey, gameManifest, kvManifests); err != nil {
			return nil, err
		}
	}

	absManifestFilename := filepath.Join(manifestsDir, osAppNameKey+ManifestExt)

	manifestFile, err := os.Open(absManifestFilename)
	if err != nil {
		return nil, err
	}
	defer manifestFile.Close()

	return ReadManifest(manifestFile)
}

func FetchManifests(key string, gameManifest *GameManifest, kvManifests *kevlar.Store) error {

	manifestUrls, err := gameManifest.Urls()
	if err != nil {
		return err
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	var downloaded bool

	for _, manifestUrl := range manifestUrls {
		if err = FetchManifest(key, manifestUrl, client, kvManifests); err == nil {
			downloaded = true
			break
		}
	}

	if !downloaded {
		return errors.New("unable to successfully download at least one manifest")
	}

	return nil
}

func FetchManifest(key string, manifestUrl *url.URL, client *http.Client, kvManifests *kevlar.Store) error {

	req, err := http.NewRequest(http.MethodGet, manifestUrl.String(), nil)
	if err != nil {
		return err
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return errors.New(resp.Status)
	}

	return kvManifests.Set(key, resp.Body)
}
