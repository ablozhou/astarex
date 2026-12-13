package data

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
)

// CipherInfo can be exposed by Stat without disclosing the wrapped file key.
type CipherInfo struct {
	Version   int    `json:"version"`
	Algorithm string `json:"algorithm"`
	KeyID     string `json:"key_id"`
}

type KeyEnvelope struct {
	CipherInfo
	WrappedKey []byte `json:"wrapped_key"`
}

func wrappingKey(master []byte) ([]byte, CipherInfo, error) {
	if len(master) != 32 {
		return nil, CipherInfo{}, errors.New("data: missing master key")
	}
	mac := hmac.New(sha256.New, master)
	mac.Write([]byte("astarex/file-wrap/v1"))
	kek := mac.Sum(nil)
	kid := sha256.Sum256(kek)
	return kek, CipherInfo{Version: 1, Algorithm: "AES-256-GCM", KeyID: "k1-" + hex.EncodeToString(kid[:16])}, nil
}

func (c CipherInfo) aad() []byte {
	return []byte(fmt.Sprintf("astarex/file-key/%d/%s/%s", c.Version, c.Algorithm, c.KeyID))
}

// NewFileKey wraps one random data key per encrypted file version.
// Each chunk has its own independent nonce under that file key.
func NewFileKey(master []byte) ([]byte, *KeyEnvelope, error) {
	kek, info, err := wrappingKey(master)
	if err != nil {
		return nil, nil, err
	}
	key := make([]byte, 32)
	if _, err = rand.Read(key); err != nil {
		return nil, nil, err
	}
	wrapped, err := EncryptAESGCM(kek, key, info.aad())
	if err != nil {
		return nil, nil, err
	}
	return key, &KeyEnvelope{CipherInfo: info, WrappedKey: wrapped}, nil
}

func FileKey(master []byte, env *KeyEnvelope) ([]byte, error) {
	if env == nil {
		return master, nil
	} // Original record format.
	kek, info, err := wrappingKey(master)
	if err != nil {
		return nil, err
	}
	if info != env.CipherInfo {
		return nil, errors.New("data: unknown wrapping key or cipher format")
	}
	key, err := DecryptAESGCM(kek, env.WrappedKey, info.aad())
	if err != nil || len(key) != 32 {
		return nil, ErrDecryptFailed
	}
	return key, nil
}
