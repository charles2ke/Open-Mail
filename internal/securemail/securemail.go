// Package securemail encrypts messages that are sent as secure messages:
// recipients receive a link instead of the message, and read it on the
// server after entering a password that the sender gave them.
//
// The key is derived from both the password and the secret token of the
// link. The server stores only a hash of the token, so the stored messages
// cannot be decrypted, nor their password guessed offline, from a copy of
// the database alone.
package securemail

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"runtime"

	"golang.org/x/crypto/argon2"
)

// ErrWrongPassword is returned by Open when the password (or the token)
// doesn't match the one the message was sealed with.
var ErrWrongPassword = errors.New("wrong password")

// Argon2id parameters, as recommended by OWASP (19 MiB, two passes, one
// lane). They are stored with each message so that they can change later.
const (
	argonTime    = 2
	argonMemory  = 19 * 1024
	argonThreads = 1
	keyLen       = 32
	tokenLen     = 32
	saltLen      = 16
	hkdfInfo     = "titomail secure message v1"
)

// derivations limits concurrent key derivations, which are slow and use
// memory by design, so that bursts of attempts queue instead of exhausting
// the server.
var derivations = make(chan struct{}, max(1, min(4, runtime.GOMAXPROCS(0))))

// Params are the key derivation parameters of a sealed message.
type Params struct {
	Time    uint32
	Memory  uint32
	Threads uint8
}

// Sealed is an encrypted message.
type Sealed struct {
	Params Params
	Salt   []byte
	Nonce  []byte
	Data   []byte
}

// NewToken returns a new random link token.
func NewToken() string {
	b := make([]byte, tokenLen)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// ValidToken reports whether s looks like a token returned by NewToken.
func ValidToken(s string) bool {
	b, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil && len(b) == tokenLen
}

// ID returns the identifier under which the message with the token is
// stored. The token cannot be derived from it.
func ID(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func deriveKey(token, password string, salt []byte, p Params) ([]byte, error) {
	derivations <- struct{}{}
	pk := argon2.IDKey([]byte(password), salt, p.Time, p.Memory, p.Threads, keyLen)
	<-derivations
	return hkdf.Key(sha256.New, pk, []byte(token), hkdfInfo, keyLen)
}

func aead(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Seal encrypts plaintext with a key derived from the token and password.
func Seal(token, password string, plaintext []byte) (*Sealed, error) {
	s := &Sealed{Params: Params{Time: argonTime, Memory: argonMemory, Threads: argonThreads}, Salt: make([]byte, saltLen)}
	if _, err := rand.Read(s.Salt); err != nil {
		return nil, err
	}
	key, err := deriveKey(token, password, s.Salt, s.Params)
	if err != nil {
		return nil, err
	}
	gcm, err := aead(key)
	if err != nil {
		return nil, err
	}
	s.Nonce = make([]byte, gcm.NonceSize())
	if _, err := rand.Read(s.Nonce); err != nil {
		return nil, err
	}
	s.Data = gcm.Seal(nil, s.Nonce, plaintext, []byte(ID(token)))
	return s, nil
}

// Open decrypts a sealed message. It returns ErrWrongPassword if the token
// or password is wrong.
func Open(token, password string, s *Sealed) ([]byte, error) {
	// Refuse parameters that would make a stored message expensive to try.
	if s.Params.Time == 0 || s.Params.Time > 10 || s.Params.Memory == 0 || s.Params.Memory > 256*1024 || s.Params.Threads == 0 {
		return nil, errors.New("securemail: invalid key derivation parameters")
	}
	key, err := deriveKey(token, password, s.Salt, s.Params)
	if err != nil {
		return nil, err
	}
	gcm, err := aead(key)
	if err != nil {
		return nil, err
	}
	if len(s.Nonce) != gcm.NonceSize() {
		return nil, errors.New("securemail: invalid nonce")
	}
	out, err := gcm.Open(nil, s.Nonce, s.Data, []byte(ID(token)))
	if err != nil {
		return nil, ErrWrongPassword
	}
	return out, nil
}
