package contentreports

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"io"
	"testing"

	"github.com/myronsi/messenger-back/internal/media"
)

type oneObject []byte

func (o oneObject) Get(context.Context, string) (media.Object, error) {
	return media.Object{Body: io.NopCloser(bytes.NewReader(o)), Size: int64(len(o))}, nil
}

func TestDecryptedFileCarriesTheCounterAcrossBytes(t *testing.T) {
	key := bytes.Repeat([]byte{9}, 32)
	iv := [aes.BlockSize]byte{1, 2, 3, 4, 5, 6, 7, 8, 0, 0, 0, 0, 0, 0xff, 0xff, 0xf0}
	plain := make([]byte, 70000)
	for i := range plain {
		plain[i] = byte(i % 251)
	}
	block, _ := aes.NewCipher(key)
	sealed := make([]byte, len(plain))
	cipher.NewCTR(block, iv[:]).XORKeyStream(sealed, plain)

	f := &decryptedFile{ctx: context.Background(), storage: oneObject(sealed), key: "k", size: int64(len(plain)), block: block, iv: iv}
	for _, off := range []int64{0, 255, 256, 257, 4095, 4096, 65535, 65536, 69999} {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(f)
		if err != nil || !bytes.Equal(got, plain[off:]) {
			t.Fatalf("from %d: %d bytes, %v", off, len(got), err)
		}
	}
	_ = f.Close()
}
