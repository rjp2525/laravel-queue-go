package queue

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/phpserialize"
)

var errDecrypt = errors.New("could not decrypt the data")

// Encrypter reads and writes the data.command of jobs that implement
// Laravel's ShouldBeEncrypted, the way Illuminate\Encryption\Encrypter does.
type Encrypter struct {
	gcm  bool
	keys [][]byte // the current key first, then the previous ones
}

// NewEncrypter takes the APP_KEY (raw or "base64:" prefixed), Laravel's
// config('app.cipher') ("AES-256-CBC" unless you changed it) and the
// APP_PREVIOUS_KEYS, which are tried in order when decrypting.
func NewEncrypter(key, cipherName string, previousKeys ...string) (*Encrypter, error) {
	var size int
	e := &Encrypter{}
	switch strings.ToLower(cipherName) {
	case "aes-128-cbc":
		size = 16
	case "aes-256-cbc":
		size = 32
	case "aes-128-gcm":
		size, e.gcm = 16, true
	case "aes-256-gcm":
		size, e.gcm = 32, true
	default:
		return nil, fmt.Errorf("unsupported cipher %q", cipherName)
	}
	for _, k := range append([]string{key}, previousKeys...) {
		if b64, ok := strings.CutPrefix(k, "base64:"); ok {
			decoded, err := base64.StdEncoding.DecodeString(b64)
			if err != nil {
				return nil, fmt.Errorf("decode base64 key: %w", err)
			}
			k = string(decoded)
		}
		if len(k) != size {
			return nil, fmt.Errorf("%s needs a %d byte key, got %d", cipherName, size, len(k))
		}
		e.keys = append(e.keys, []byte(k))
	}
	return e, nil
}

type encryptedPayload struct {
	IV    *string `json:"iv"`
	Value *string `json:"value"`
	MAC   *string `json:"mac"`
	Tag   *string `json:"tag"`
}

// encryptCommand is Laravel's encrypt(serialize($job)): encrypt() serializes
// its input again, so the plaintext is the command as a PHP string.
func (e *Encrypter) encryptCommand(command string) (string, error) {
	plain, err := phpserialize.Encode(command)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(e.keys[0])
	if err != nil {
		return "", err
	}

	var iv, ciphertext, tag []byte
	if e.gcm {
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return "", err
		}
		iv = make([]byte, aead.NonceSize())
		_, _ = rand.Read(iv)
		sealed := aead.Seal(nil, iv, []byte(plain), nil)
		ciphertext, tag = sealed[:len(plain)], sealed[len(plain):]
	} else {
		iv = make([]byte, aes.BlockSize)
		_, _ = rand.Read(iv)
		pad := aes.BlockSize - len(plain)%aes.BlockSize
		ciphertext = append([]byte(plain), bytes.Repeat([]byte{byte(pad)}, pad)...)
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(ciphertext, ciphertext)
	}

	ivB64 := base64.StdEncoding.EncodeToString(iv)
	value := base64.StdEncoding.EncodeToString(ciphertext)
	tagB64 := base64.StdEncoding.EncodeToString(tag)
	mac := ""
	if !e.gcm {
		mac = macFor(e.keys[0], ivB64, value)
	}
	out, err := json.Marshal(encryptedPayload{IV: &ivB64, Value: &value, MAC: &mac, Tag: &tagB64})
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(out), nil
}

// decryptCommand reverses encryptCommand, trying every key like Laravel's
// Encrypter::decrypt.
func (e *Encrypter) decryptCommand(payload string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return "", fmt.Errorf("the payload is invalid: %w", err)
	}
	var p encryptedPayload
	if err := json.Unmarshal(raw, &p); err != nil || p.IV == nil || p.Value == nil || p.MAC == nil {
		return "", errors.New("the payload is invalid")
	}
	iv, err := base64.StdEncoding.DecodeString(*p.IV)
	ivSize := aes.BlockSize
	if e.gcm {
		ivSize = 12
	}
	if err != nil || len(iv) != ivSize {
		return "", errors.New("the payload is invalid")
	}
	ciphertext, err := base64.StdEncoding.DecodeString(*p.Value)
	if err != nil {
		return "", errDecrypt
	}
	var tag []byte
	if p.Tag != nil && *p.Tag != "" {
		if tag, err = base64.StdEncoding.DecodeString(*p.Tag); err != nil {
			return "", errDecrypt
		}
	}

	var plain []byte
	if e.gcm {
		plain, err = e.openGCM(iv, ciphertext, tag)
	} else {
		plain, err = e.openCBC(iv, ciphertext, tag, *p.IV, *p.Value, *p.MAC)
	}
	if err != nil {
		return "", err
	}

	decoded, err := phpserialize.DecodeBytes(plain)
	if err != nil {
		return "", fmt.Errorf("unserialize decrypted command: %w", err)
	}
	command, ok := decoded.(string)
	if !ok {
		return "", fmt.Errorf("decrypted command is a %T, not a serialized job", decoded)
	}
	return command, nil
}

func (e *Encrypter) openGCM(iv, ciphertext, tag []byte) ([]byte, error) {
	if len(tag) != 16 {
		return nil, errDecrypt
	}
	sealed := append(append([]byte{}, ciphertext...), tag...)
	for _, key := range e.keys {
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		if plain, err := aead.Open(nil, iv, sealed, nil); err == nil {
			return plain, nil
		}
	}
	return nil, errDecrypt
}

func (e *Encrypter) openCBC(iv, ciphertext, tag []byte, ivB64, value, mac string) ([]byte, error) {
	if tag != nil {
		return nil, errors.New("unable to use tag because the cipher algorithm does not support AEAD")
	}
	var key []byte
	for _, k := range e.keys {
		if hmac.Equal([]byte(macFor(k, ivB64, value)), []byte(mac)) {
			key = k
			break
		}
	}
	if key == nil {
		return nil, errors.New("the MAC is invalid")
	}
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, errDecrypt
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ciphertext)
	pad := int(plain[len(plain)-1])
	if pad == 0 || pad > aes.BlockSize || !bytes.Equal(plain[len(plain)-pad:], bytes.Repeat([]byte{byte(pad)}, pad)) {
		return nil, errDecrypt
	}
	return plain[:len(plain)-pad], nil
}

// macFor is Laravel's hash_hmac('sha256', $iv.$value, $key) over the base64
// strings, hex encoded.
func macFor(key []byte, iv, value string) string {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(iv))
	h.Write([]byte(value))
	return hex.EncodeToString(h.Sum(nil))
}
