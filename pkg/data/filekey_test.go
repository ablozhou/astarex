package data

import (
	"bytes"
	"testing"
)

func TestFileKey(t *testing.T) {
	master := bytes.Repeat([]byte{42}, 32)
	a, one, err := NewFileKey(master)
	if err != nil {
		t.Fatal(err)
	}
	b, two, err := NewFileKey(master)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(a, b) || one.KeyID != two.KeyID {
		t.Fatal("key isolation")
	}
	recovered, err := FileKey(master, one)
	if err != nil || !bytes.Equal(a, recovered) {
		t.Fatal(err)
	}
	if _, err = FileKey(b, one); err == nil {
		t.Fatal("wrong master")
	}
	one.WrappedKey[0] ^= 1
	if _, err = FileKey(master, one); err == nil {
		t.Fatal("modified key")
	}
	two.Version++
	if _, err = FileKey(master, two); err == nil {
		t.Fatal("unknown version")
	}
}
