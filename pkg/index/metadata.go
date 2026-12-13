package index

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"

	"github.com/ablozhou/astarex/pkg/data"
)

// AXM1 is selected by the signed account record, never by untrusted object
// bytes. The storage layer still performs CAS against the opaque root ETag.
const MetadataFormat = "AXM1"

func (m *Manager) metadataKey() ([]byte, error) {
	if m.MetadataFormat != MetadataFormat || len(m.DataKey) != 32 {
		return nil, errors.New("index: unsupported metadata format or missing key")
	}
	mac := hmac.New(sha256.New, m.DataKey)
	mac.Write([]byte("astarex/metadata/v1/" + m.UserHash))
	return mac.Sum(nil), nil
}

func (m *Manager) encodeMetadata(kind string, v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil || m.MetadataFormat == "" {
		return b, err
	}
	key, err := m.metadataKey()
	if err != nil {
		return nil, err
	}
	sealed, err := data.EncryptAESGCM(key, b, []byte(MetadataFormat+"/"+kind))
	if err != nil {
		return nil, err
	}
	return append([]byte(MetadataFormat), sealed...), nil
}

func (m *Manager) decodeMetadata(kind string, b []byte, v any) error {
	if m.MetadataFormat != "" {
		key, err := m.metadataKey()
		if err != nil {
			return err
		}
		if !bytes.HasPrefix(b, []byte(MetadataFormat)) {
			return ErrIntegrity
		}
		b, err = data.DecryptAESGCM(key, b[len(MetadataFormat):], []byte(MetadataFormat+"/"+kind))
		if err != nil {
			return ErrIntegrity
		}
	}
	return json.Unmarshal(b, v)
}
