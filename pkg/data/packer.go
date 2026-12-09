package data

import (
	"bytes"
)

// PackRecordMeta describes a single logical file's record inside an immutable Pack Object.
type PackRecordMeta struct {
	Offset       int64  `json:"offset"`
	Length       int64  `json:"length"`
	LogicalSize  int64  `json:"logical_size"`
	Compressed   bool   `json:"compressed"`
	Encrypted    bool   `json:"encrypted"`
	RecordDigest string `json:"record_digest"`
}

// PackBuilder aggregates multiple 16KB-4MB files into an immutable Pack Object.
type PackBuilder struct {
	buf     bytes.Buffer
	records []PackRecordMeta
}

func NewPackBuilder() *PackBuilder {
	return &PackBuilder{}
}

// Append encodes and appends a file record to the Pack, returning its PackRecordMeta.
func (pb *PackBuilder) Append(plain []byte, filename string, encrypt bool, key []byte, aad []byte) (PackRecordMeta, error) {
	encoded, compressed, digest, err := EncodeRecord(plain, filename, encrypt, key, aad)
	if err != nil {
		return PackRecordMeta{}, err
	}
	off := int64(pb.buf.Len())
	_, _ = pb.buf.Write(encoded)
	meta := PackRecordMeta{
		Offset:       off,
		Length:       int64(len(encoded)),
		LogicalSize:  int64(len(plain)),
		Compressed:   compressed,
		Encrypted:    encrypt,
		RecordDigest: digest,
	}
	pb.records = append(pb.records, meta)
	return meta, nil
}

// Len returns the current byte size of the Pack buffer.
func (pb *PackBuilder) Len() int {
	return pb.buf.Len()
}

// Build finalizes the Pack bytes and returns its BLAKE3 CID and bytes.
func (pb *PackBuilder) Build() (cid string, blob []byte) {
	blob = pb.buf.Bytes()
	cid = ComputeCID(blob)
	return cid, blob
}

// NeedsCompaction returns true when deleted holes exceed 50% of total pack size.
func NeedsCompaction(liveBytes, totalBytes int64) bool {
	if totalBytes <= 0 {
		return false
	}
	return liveBytes*2 < totalBytes
}
