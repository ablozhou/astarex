package data

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"

	"github.com/klauspost/compress/zstd"
	"github.com/zeebo/blake3"
)

var (
	ErrDecryptFailed  = errors.New("data: decryption or authentication failed")
	ErrDigestMismatch = errors.New("data: record BLAKE3 digest mismatch")
)

var (
	zstdEncOnce sync.Once
	zstdEnc     *zstd.Encoder
	zstdDecOnce sync.Once
	zstdDec     *zstd.Decoder
)

func getZstdEncoder() *zstd.Encoder {
	zstdEncOnce.Do(func() {
		zstdEnc, _ = zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault))
	})
	return zstdEnc
}

func getZstdDecoder() *zstd.Decoder {
	zstdDecOnce.Do(func() {
		zstdDec, _ = zstd.NewReader(nil)
	})
	return zstdDec
}

// ComputeCID returns the BLAKE3 content-addressed identifier ("b3:<hex>").
func ComputeCID(b []byte) string {
	sum := blake3.Sum256(b)
	return "b3:" + hex.EncodeToString(sum[:])
}

// ShouldCompress returns false for already-compressed media, archive, or ML weight formats.
func ShouldCompress(filename string) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	switch ext {
	case ".mp4", ".mkv", ".mov", ".avi", ".webm",
		".jpg", ".jpeg", ".png", ".webp", ".gif", ".avif",
		".zip", ".gz", ".tgz", ".zst", ".xz", ".7z", ".rar", ".bz2",
		".safetensors", ".parquet", ".mp3", ".aac", ".flac", ".ogg", ".woff2":
		return false
	default:
		return true
	}
}

// CompressZstd compresses data using Zstd.
func CompressZstd(b []byte) []byte {
	return getZstdEncoder().EncodeAll(b, make([]byte, 0, len(b)/2))
}

// DecompressZstd decompresses Zstd-encoded data.
func DecompressZstd(b []byte) ([]byte, error) {
	return getZstdDecoder().DecodeAll(b, nil)
}

// EncryptAESGCM seals plaintext with AES-256-GCM using a fresh 12-byte random nonce.
func EncryptAESGCM(key []byte, plaintext []byte, aad []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("data: AES-256-GCM requires 32-byte key, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plaintext, aad), nil
}

// DecryptAESGCM decrypts and authenticates an AES-256-GCM payload.
func DecryptAESGCM(key []byte, sealed []byte, aad []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("data: AES-256-GCM requires 32-byte key, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	ns := gcm.NonceSize()
	if len(sealed) < ns {
		return nil, ErrDecryptFailed
	}
	plain, err := gcm.Open(nil, sealed[:ns], sealed[ns:], aad)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecryptFailed, err)
	}
	return plain, nil
}

// EncodeRecord optionally compresses and encrypts a logical payload, returning the encoded bytes,
// whether compression was applied, and the plaintext BLAKE3 digest.
func EncodeRecord(plain []byte, filename string, encrypt bool, key []byte, aad []byte) (encoded []byte, compressed bool, digest string, err error) {
	digest = ComputeCID(plain)
	payload := plain

	if len(plain) > 0 && ShouldCompress(filename) {
		comp := CompressZstd(plain)
		if len(comp) < len(plain) {
			payload = comp
			compressed = true
		}
	}

	if encrypt {
		sealed, err := EncryptAESGCM(key, payload, aad)
		if err != nil {
			return nil, false, "", err
		}
		payload = sealed
	}

	return payload, compressed, digest, nil
}

// DecodeRecord decrypts, decompresses, and verifies the plaintext BLAKE3 digest.
func DecodeRecord(encoded []byte, compressed bool, encrypted bool, key []byte, aad []byte, expectedDigest string) ([]byte, error) {
	payload := encoded
	if encrypted {
		plain, err := DecryptAESGCM(key, payload, aad)
		if err != nil {
			return nil, err
		}
		payload = plain
	}
	if compressed {
		decomp, err := DecompressZstd(payload)
		if err != nil {
			return nil, err
		}
		payload = decomp
	}
	if expectedDigest != "" && ComputeCID(payload) != expectedDigest {
		return nil, ErrDigestMismatch
	}
	return payload, nil
}
