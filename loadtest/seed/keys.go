package main

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
)

func b64(b []byte) string { return base64.RawStdEncoding.EncodeToString(b) }

func publicOf(k ed25519.PrivateKey) string {
	pub, _ := k.Public().(ed25519.PublicKey)
	return b64(pub)
}

func curveKey() (string, error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	return b64(k.PublicKey().Bytes()), nil
}

func signedContent(obj map[string]any) ([]byte, error) {
	clean := make(map[string]any, len(obj))
	for k, v := range obj {
		if k != "signatures" && k != "unsigned" {
			clean[k] = v
		}
	}
	return json.Marshal(clean)
}

func sign(obj map[string]any, mxid, keyID string, key ed25519.PrivateKey) error {
	msg, err := signedContent(obj)
	if err != nil {
		return err
	}
	sigs, _ := obj["signatures"].(map[string]any)
	if sigs == nil {
		sigs = map[string]any{}
		obj["signatures"] = sigs
	}
	byUser, _ := sigs[mxid].(map[string]any)
	if byUser == nil {
		byUser = map[string]any{}
		sigs[mxid] = byUser
	}
	byUser[keyID] = b64(ed25519.Sign(key, msg))
	return nil
}

func signed(obj map[string]any, mxid, keyID string, key ed25519.PrivateKey) (json.RawMessage, error) {
	if err := sign(obj, mxid, keyID, key); err != nil {
		return nil, err
	}
	return json.Marshal(obj)
}

type identity struct {
	mxid                             string
	master, selfSigning, userSigning ed25519.PrivateKey
}

func derivedKey(secret, username, usage string) (ed25519.PrivateKey, error) {
	seed, err := hkdf.Key(sha256.New, []byte(secret), nil, "messenger/loadtest/"+username+"/"+usage, ed25519.SeedSize)
	if err != nil {
		return nil, err
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func newIdentity(secret, username, mxid string) (identity, error) {
	id := identity{mxid: mxid}
	for usage, k := range map[string]*ed25519.PrivateKey{"master": &id.master, "self_signing": &id.selfSigning, "user_signing": &id.userSigning} {
		key, err := derivedKey(secret, username, usage)
		if err != nil {
			return identity{}, err
		}
		*k = key
	}
	return id, nil
}

func (id identity) masterKeyID() string { return "ed25519:" + publicOf(id.master) }

func (id identity) crossKey(usage string, k ed25519.PrivateKey) (json.RawMessage, error) {
	pub := publicOf(k)
	obj := map[string]any{"user_id": id.mxid, "usage": []any{usage}, "keys": map[string]any{"ed25519:" + pub: pub}}
	if usage == "master" {
		return json.Marshal(obj)
	}
	return signed(obj, id.mxid, id.masterKeyID(), id.master)
}

func (id identity) backupAuthData() (json.RawMessage, error) {
	pub, err := curveKey()
	if err != nil {
		return nil, err
	}
	return signed(map[string]any{"public_key": pub}, id.mxid, id.masterKeyID(), id.master)
}

type device struct {
	id  string
	key ed25519.PrivateKey
	obj map[string]any
}

func newDevice(mxid, deviceID string) (device, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return device{}, err
	}
	curve, err := curveKey()
	if err != nil {
		return device{}, err
	}
	d := device{id: deviceID, key: priv, obj: map[string]any{
		"user_id": mxid, "device_id": deviceID,
		"algorithms": []any{"m.olm.v1.curve25519-aes-sha2", "m.megolm.v1.aes-sha2"},
		"keys":       map[string]any{"ed25519:" + deviceID: publicOf(priv), "curve25519:" + deviceID: curve},
	}}
	return d, sign(d.obj, mxid, d.keyID(), priv)
}

func (d device) keyID() string { return "ed25519:" + d.id }

func keyName(n uint32) string {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], n)
	return "signed_curve25519:" + b64(b[:])
}

func (d device) curveKeys(mxid string, count uint32, fallback bool) (map[string]json.RawMessage, error) {
	out := make(map[string]json.RawMessage, count)
	for n := range count {
		pub, err := curveKey()
		if err != nil {
			return nil, err
		}
		obj := map[string]any{"key": pub}
		name := keyName(n + 1)
		if fallback {
			obj["fallback"] = true
			name = keyName(1 << 24)
		}
		raw, err := signed(obj, mxid, d.keyID(), d.key)
		if err != nil {
			return nil, fmt.Errorf("one-time key: %w", err)
		}
		out[name] = raw
	}
	return out, nil
}
