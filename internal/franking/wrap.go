package franking

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
)

const wrapLabel = "messenger report file key v1"

var ErrUnwrap = errors.New("franking: the wrapped key cannot be opened")

func (k *Keys) wrapAEAD(keyID string) (cipher.AEAD, error) {
	if k == nil {
		return nil, ErrUnwrap
	}
	secret, ok := k.keys[keyID]
	if !ok {
		return nil, ErrUnwrap
	}
	key, err := hkdf.Key(sha256.New, secret, nil, wrapLabel, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (k *Keys) Wrap(plain, aad []byte) (string, []byte, error) {
	if k == nil {
		return "", nil, ErrUnwrap
	}
	aead, err := k.wrapAEAD(k.current)
	if err != nil {
		return "", nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", nil, err
	}
	return k.current, aead.Seal(nonce, nonce, plain, aad), nil
}

func (k *Keys) Unwrap(keyID string, wrapped, aad []byte) ([]byte, error) {
	aead, err := k.wrapAEAD(keyID)
	if err != nil {
		return nil, err
	}
	if len(wrapped) < aead.NonceSize() {
		return nil, ErrUnwrap
	}
	plain, err := aead.Open(nil, wrapped[:aead.NonceSize()], wrapped[aead.NonceSize():], aad)
	if err != nil {
		return nil, ErrUnwrap
	}
	return plain, nil
}
