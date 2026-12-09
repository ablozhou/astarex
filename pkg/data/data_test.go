package data

import (
	"bytes"
	"crypto/rand"
	"testing"
)

func TestEncodeDecodeRecord(t *testing.T) {
	key := make([]byte, 32)
	_, _ = rand.Read(key)

	plain := bytes.Repeat([]byte("astarex-memory-vault-line\n"), 200)
	enc, comp, digest, err := EncodeRecord(plain, "memory.md", true, key, []byte("/.agents/memory.md"))
	if err != nil {
		t.Fatalf("EncodeRecord: %v", err)
	}
	if !comp {
		t.Fatalf("expected Zstd compression for .md")
	}

	dec, err := DecodeRecord(enc, comp, true, key, []byte("/.agents/memory.md"), digest)
	if err != nil {
		t.Fatalf("DecodeRecord: %v", err)
	}
	if !bytes.Equal(dec, plain) {
		t.Fatalf("decoded mismatch")
	}

	// Wrong AAD must fail
	if _, err := DecodeRecord(enc, comp, true, key, []byte("/.agents/other.md"), digest); err == nil {
		t.Fatalf("expected AAD mismatch to fail")
	}
}

func TestFastCDCAndPackBuilder(t *testing.T) {
	buf := make([]byte, 512*1024)
	_, _ = rand.Read(buf)
	chunks := FastCDC(buf, 64*1024, 128*1024, 256*1024)
	if len(chunks) < 2 {
		t.Fatalf("expected >= 2 FastCDC chunks, got %d", len(chunks))
	}
	var reassembled []byte
	for _, c := range chunks {
		reassembled = append(reassembled, c...)
	}
	if !bytes.Equal(reassembled, buf) {
		t.Fatalf("FastCDC reassembly mismatch")
	}

	pb := NewPackBuilder()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	m1, err := pb.Append([]byte("hello-1"), "a.txt", true, key, []byte("a.txt"))
	if err != nil {
		t.Fatalf("Append 1: %v", err)
	}
	m2, err := pb.Append([]byte("hello-2"), "b.txt", true, key, []byte("b.txt"))
	if err != nil {
		t.Fatalf("Append 2: %v", err)
	}
	cid, blob := pb.Build()
	if cid == "" || len(blob) == 0 {
		t.Fatalf("empty pack")
	}

	// Verify range extraction from pack
	d1, err := DecodeRecord(blob[m1.Offset:m1.Offset+m1.Length], m1.Compressed, m1.Encrypted, key, []byte("a.txt"), m1.RecordDigest)
	if err != nil || string(d1) != "hello-1" {
		t.Fatalf("pack record 1 decode: %q, err=%v", string(d1), err)
	}
	d2, err := DecodeRecord(blob[m2.Offset:m2.Offset+m2.Length], m2.Compressed, m2.Encrypted, key, []byte("b.txt"), m2.RecordDigest)
	if err != nil || string(d2) != "hello-2" {
		t.Fatalf("pack record 2 decode: %q, err=%v", string(d2), err)
	}
}
