// Package aisettings stores the AI providers and the model chain chosen in Settings, and turns
// them into an llm.Provider. API keys are encrypted at rest with AES-256-GCM; the plaintext key
// is only ever held in memory to call the provider, and is never returned to the UI or logged.
package aisettings

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
)

// box encrypts small secrets. The AES key is derived from the server secret with HKDF, so the
// same secret can also key sessions without the two uses sharing a key.
type box struct{ aead cipher.AEAD }

func newBox(secret []byte) (*box, error) {
	if len(secret) < 16 {
		return nil, errors.New("aisettings: encryption secret too short")
	}
	key, err := hkdf.Key(sha256.New, secret, nil, "skillpilot ai provider api keys v1", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &box{aead: aead}, nil
}

// seal returns nonce||ciphertext. aad binds the ciphertext to its row, so a key copied into
// another provider row does not decrypt.
func (b *box) seal(plain string, aad []byte) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return b.aead.Seal(nonce, nonce, []byte(plain), aad), nil
}

func (b *box) open(sealed, aad []byte) (string, error) {
	n := b.aead.NonceSize()
	if len(sealed) < n {
		return "", errors.New("aisettings: ciphertext too short")
	}
	plain, err := b.aead.Open(nil, sealed[:n], sealed[n:], aad)
	if err != nil {
		return "", fmt.Errorf("aisettings: cannot decrypt API key (was the encryption secret changed?): %w", err)
	}
	return string(plain), nil
}

func hint(key string) string {
	if len(key) <= 4 {
		return "••••"
	}
	return "••••" + key[len(key)-4:]
}
