package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"search-engine/pkg/engine"
)

const keyState = "administrator_keys"

type KeyInfo struct {
	ID      string    `json:"id"`
	Label   string    `json:"label"`
	Created time.Time `json:"created"`
}

type keyRecord struct {
	KeyInfo
	Digest string
}

func Keys(e *engine.Engine) ([]KeyInfo, error) {
	state, err := e.State(keyState)
	if err != nil {
		return nil, err
	}
	result := make([]KeyInfo, 0, len(state))
	for _, v := range state {
		var record keyRecord
		if err := json.Unmarshal(v, &record); err != nil {
			return nil, err
		}
		result = append(result, record.KeyInfo)
	}
	return result, nil
}

func keyDigest(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func NewKey(e *engine.Engine, label string) (KeyInfo, string, error) {
	if len(label) > 128 {
		return KeyInfo{}, "", engine.ErrLimit
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return KeyInfo{}, "", err
	}
	token := "se_" + base64.RawURLEncoding.EncodeToString(raw[:])
	digest := keyDigest(token)
	info := KeyInfo{digest[:24], strings.TrimSpace(label), time.Now().UTC()}
	b, err := json.Marshal(keyRecord{info, digest})
	if err != nil {
		return KeyInfo{}, "", err
	}
	if err := e.SaveState(keyState, info.ID, b); err != nil {
		return KeyInfo{}, "", err
	}
	return info, token, nil
}

func RevokeKey(e *engine.Engine, id string) error {
	state, err := e.State(keyState)
	if err != nil {
		return err
	}
	if state[id] == nil {
		return engine.ErrNotFound
	}
	return e.SaveState(keyState, id, nil)
}

func loadKeys(e *engine.Engine) (map[string]bool, error) {
	state, err := e.State(keyState)
	if err != nil {
		return nil, err
	}
	result := map[string]bool{}
	for _, v := range state {
		var record keyRecord
		if err := json.Unmarshal(v, &record); err != nil {
			return nil, err
		}
		result[record.Digest] = true
	}
	return result, nil
}
