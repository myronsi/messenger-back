package franking

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	MinKeyBytes     = 32
	CommitmentBytes = 32
	FrankingKeyLen  = 32
)

var keyIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

type Stamp struct {
	Commitment string    `json:"commitment"`
	Tag        string    `json:"tag"`
	KeyID      string    `json:"key_id"`
	At         time.Time `json:"at"`
}

type Keys struct {
	current string
	keys    map[string][]byte
}

func Parse(current string, old []string) (*Keys, error) {
	if current == "" {
		return nil, nil
	}
	k := &Keys{keys: map[string][]byte{}}
	id, err := k.add(current)
	if err != nil {
		return nil, err
	}
	k.current = id
	for _, o := range old {
		if strings.TrimSpace(o) == "" {
			continue
		}
		if _, err := k.add(o); err != nil {
			return nil, err
		}
	}
	return k, nil
}

func (k *Keys) add(spec string) (string, error) {
	id, raw, ok := strings.Cut(strings.TrimSpace(spec), ":")
	if !ok || !keyIDPattern.MatchString(id) {
		return "", errors.New("a franking key is <key id>:<base64 key>, the id 1 to 32 letters, digits, - or _")
	}
	key, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		if key, err = base64.RawStdEncoding.DecodeString(raw); err != nil {
			return "", errors.New("a franking key must be base64")
		}
	}
	if len(key) < MinKeyBytes {
		return "", fmt.Errorf("a franking key needs at least %d bytes", MinKeyBytes)
	}
	if _, dup := k.keys[id]; dup {
		return "", fmt.Errorf("franking key id %q is used twice", id)
	}
	k.keys[id] = key
	return id, nil
}

func DecodeCommitment(s string) ([]byte, bool) {
	b, err := base64.RawStdEncoding.DecodeString(s)
	return b, err == nil && len(b) == CommitmentBytes
}

func (k *Keys) Stamp(commitment []byte, chatID, senderID, messageID int64, at time.Time) Stamp {
	at = at.UTC().Truncate(time.Millisecond)
	return Stamp{
		Commitment: base64.RawStdEncoding.EncodeToString(commitment),
		Tag:        base64.RawStdEncoding.EncodeToString(tag(k.keys[k.current], commitment, chatID, senderID, messageID, at)),
		KeyID:      k.current, At: at,
	}
}

func (k *Keys) VerifyStamp(s Stamp, chatID, senderID, messageID int64) bool {
	if k == nil {
		return false
	}
	key, ok := k.keys[s.KeyID]
	if !ok {
		return false
	}
	commitment, ok := DecodeCommitment(s.Commitment)
	if !ok {
		return false
	}
	got, err := base64.RawStdEncoding.DecodeString(s.Tag)
	if err != nil {
		return false
	}
	return hmac.Equal(got, tag(key, commitment, chatID, senderID, messageID, s.At.UTC()))
}

func Opens(s Stamp, frankingKey []byte, plaintext string) bool {
	commitment, ok := DecodeCommitment(s.Commitment)
	if !ok || len(frankingKey) != FrankingKeyLen {
		return false
	}
	mac := hmac.New(sha256.New, frankingKey)
	mac.Write([]byte(plaintext))
	return hmac.Equal(mac.Sum(nil), commitment)
}

func tag(key, commitment []byte, chatID, senderID, messageID int64, at time.Time) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(commitment)
	b, _ := binary.Append(nil, binary.BigEndian, [4]int64{chatID, senderID, messageID, at.UnixMilli()})
	mac.Write(b)
	return mac.Sum(nil)
}
