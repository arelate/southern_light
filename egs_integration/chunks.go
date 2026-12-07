package egs_integration

import "uuid"

const chunkMagic = 0xB1FE3AA2

// ChunkHeader is the preamble of a chunk file. Offset is the absolute
// offset of the chunk data within the file.
type ChunkHeader struct {
	Magic          uint32
	Version        uint32
	Offset         uint32
	SizeCompressed uint32
	Uuid           uuid.UUID
	RollingHash    uint64
	Storage        uint8
	ShaHash        []byte
	HashType       uint32
}
