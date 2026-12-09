package data

import (
	"crypto/sha256"
	"encoding/binary"
)

const (
	InlineThreshold    = 16 * 1024       // < 16KB stored inline in index leaf page
	LargeFileThreshold = 4 * 1024 * 1024 // > 4MB striped across chunks
	DefaultChunkSize   = 4 * 1024 * 1024 // 4MB default stripe chunk
	DefaultPackTarget  = 16 * 1024 * 1024
)

var gearTable [256]uint64

func init() {
	for i := 0; i < 256; i++ {
		h := sha256.Sum256([]byte{byte(i), 'a', 'x'})
		gearTable[i] = binary.LittleEndian.Uint64(h[:8])
	}
}

// ChunkData splits data into chunks (> 4MB tier).
// Uses fixed chunks for incompressible media/weights and FastCDC for mutable text/code/DB.
func ChunkData(b []byte, filename string, chunkSize int) [][]byte {
	if chunkSize <= 0 {
		chunkSize = DefaultChunkSize
	}
	if len(b) == 0 {
		return nil
	}
	if !ShouldCompress(filename) {
		return FixedChunks(b, chunkSize)
	}
	minSize := chunkSize / 4
	if minSize < 64*1024 {
		minSize = 64 * 1024
	}
	maxSize := chunkSize * 2
	return FastCDC(b, minSize, chunkSize, maxSize)
}

// FixedChunks splits data into fixed-size chunks.
func FixedChunks(b []byte, size int) [][]byte {
	if size <= 0 {
		size = DefaultChunkSize
	}
	var chunks [][]byte
	for off := 0; off < len(b); off += size {
		end := off + size
		if end > len(b) {
			end = len(b)
		}
		chunks = append(chunks, b[off:end])
	}
	return chunks
}

// FastCDC performs content-defined chunking using a Gear rolling hash.
func FastCDC(b []byte, minSize, avgSize, maxSize int) [][]byte {
	if len(b) <= minSize {
		return [][]byte{b}
	}
	if minSize <= 0 {
		minSize = 64 * 1024
	}
	if avgSize < minSize {
		avgSize = minSize * 2
	}
	if maxSize < avgSize {
		maxSize = avgSize * 2
	}

	bits := uint(0)
	for (1 << bits) < avgSize {
		bits++
	}
	maskS := uint64((1 << (bits + 1)) - 1)
	maskL := uint64((1 << (bits - 1)) - 1)

	var chunks [][]byte
	start := 0
	for start < len(b) {
		rem := len(b) - start
		if rem <= minSize {
			chunks = append(chunks, b[start:])
			break
		}
		limit := maxSize
		if rem < limit {
			limit = rem
		}
		normal := avgSize
		if normal > limit {
			normal = limit
		}

		var fp uint64
		cut := limit
		i := start + minSize
		for ; i < start+normal; i++ {
			fp = (fp << 1) + gearTable[b[i]]
			if (fp & maskS) == 0 {
				cut = i - start
				break
			}
		}
		if cut == limit {
			for ; i < start+limit; i++ {
				fp = (fp << 1) + gearTable[b[i]]
				if (fp & maskL) == 0 {
					cut = i - start
					break
				}
			}
		}

		chunks = append(chunks, b[start:start+cut])
		start += cut
	}
	return chunks
}
