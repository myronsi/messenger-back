package contentreports

import (
	"encoding/base64"
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/gocql/gocql"
	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

const (
	MsgTypeAlbum   = "io.messenger.album"
	FileKeyBytes   = 32
	FileIVBytes    = 16
	MaxFilenameLen = 255
)

var mimePattern = regexp.MustCompile(`^[a-z]+/[a-z0-9][a-z0-9.+-]{0,99}$`)

type encryptedFile struct {
	URL string `json:"url"`
	Key struct {
		Alg string `json:"alg"`
		K   string `json:"k"`
	} `json:"key"`
	IV     string `json:"iv"`
	Hashes struct {
		SHA256 string `json:"sha256"`
	} `json:"hashes"`
	V string `json:"v"`
}

type mediaInfo struct {
	Mimetype string `json:"mimetype"`
	Filename string `json:"io.messenger.filename"`
}

type mediaItem struct {
	MsgType string         `json:"msgtype"`
	Body    string         `json:"body"`
	File    *encryptedFile `json:"file"`
	Info    mediaInfo      `json:"info"`
}

type mediaContent struct {
	mediaItem
	Items []mediaItem `json:"items"`
}

type reportedFile struct {
	attachment  uuid.UUID
	kind        string
	filename    string
	contentType string
	key, iv     []byte
	sha256      []byte
}

type verifiedContent struct {
	text  string
	names []string
	files []reportedFile
}

func (c mediaContent) items() []mediaItem {
	if c.MsgType == MsgTypeAlbum {
		return c.Items
	}
	return []mediaItem{c.mediaItem}
}

func decodeUnpadded(enc *base64.Encoding, s string, n int) ([]byte, bool) {
	b, err := enc.DecodeString(strings.TrimRight(s, "="))
	return b, err == nil && len(b) == n
}

func cleanFilename(name string) string {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	var b strings.Builder
	for _, r := range name {
		if r >= 0x20 && r != 0x7f && r != '"' {
			b.WriteRune(r)
		}
	}
	name = strings.TrimSpace(b.String())
	for len(name) > MaxFilenameLen {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	if name == "" || name == "." || name == "/" {
		return "file"
	}
	return name
}

func (f encryptedFile) parse() (reportedFile, bool) {
	id, err := uuid.Parse(f.URL)
	if err != nil || f.V != "v2" || f.Key.Alg != "A256CTR" {
		return reportedFile{}, false
	}
	key, ok1 := decodeUnpadded(base64.RawURLEncoding, f.Key.K, FileKeyBytes)
	iv, ok2 := decodeUnpadded(base64.RawStdEncoding, f.IV, FileIVBytes)
	sum, ok3 := decodeUnpadded(base64.RawStdEncoding, f.Hashes.SHA256, 32)
	if !ok1 || !ok2 || !ok3 {
		return reportedFile{}, false
	}
	return reportedFile{attachment: id, key: key, iv: iv, sha256: sum}, true
}

func parseMedia(m scylla.Message, canonical []byte, attachments map[uuid.UUID]postgres.Attachment) (verifiedContent, error) {
	var c mediaContent
	if err := json.Unmarshal(canonical, &c); err != nil {
		return verifiedContent{}, frankedError("the content of message %d is not a media message", m.ID)
	}
	items := c.items()
	if len(items) == 0 || len(items) > messages.MaxAlbumItems {
		return verifiedContent{}, frankedError("the content of message %d has no files", m.ID)
	}
	own := m.AttachmentIDs()
	out := verifiedContent{text: c.Body}
	for _, it := range items {
		if it.File == nil {
			return verifiedContent{}, frankedError("a file of message %d has no key", m.ID)
		}
		f, ok := it.File.parse()
		if !ok {
			return verifiedContent{}, frankedError("a file of message %d is not an encrypted file", m.ID)
		}
		a, found := attachments[f.attachment]
		if !found || !slices.Contains(own, gocql.UUID(f.attachment)) || !a.Encrypted || a.Part != nil {
			return verifiedContent{}, frankedError("a file of message %d is not one of its files", m.ID)
		}
		f.kind, f.filename = a.Kind, cleanFilename(it.Info.Filename)
		f.contentType = "application/octet-stream"
		if mimePattern.MatchString(it.Info.Mimetype) {
			f.contentType = it.Info.Mimetype
		}
		out.names = append(out.names, f.filename)
		out.files = append(out.files, f)
	}
	return out, nil
}
