// Package password hashes passwords with Argon2id.
package password

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	memoryKiB = 19 * 1024
	passes    = 2
	threads   = 1
	saltSize  = 16
	keySize   = 32

	paramsFormat = "$argon2id$v=%d$m=%d,t=%d,p=%d"
)

// Hash returns a salted hash of password that includes the settings used to
// make it, so that [Matches] still accepts it if later versions change them.
func Hash(password string) string {
	salt := make([]byte, saltSize)
	rand.Read(salt)

	key := argon2.IDKey([]byte(password), salt, passes, memoryKiB, threads, keySize)

	return fmt.Sprintf(paramsFormat+"$%s$%s", argon2.Version, memoryKiB, passes, threads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key))
}

// Matches reports whether hash was made from password. It returns an error if
// hash is malformed or has unsupported settings.
func Matches(hash, password string) (bool, error) {
	params, encodedKey, _ := strings.CutLast(hash, "$")
	params, encodedSalt, _ := strings.CutLast(params, "$")

	var (
		version, memory, time uint32
		lanes                 uint8
	)

	if _, err := fmt.Sscanf(params, paramsFormat, &version, &memory, &time, &lanes); err != nil {
		return false, fmt.Errorf("password: malformed hash: %w", err)
	}

	if fmt.Sprintf(paramsFormat, version, memory, time, lanes) != params {
		return false, errors.New("password: malformed hash settings")
	}

	if version != argon2.Version || time == 0 || lanes == 0 {
		return false, errors.New("password: unsupported hash settings")
	}

	salt, err := base64.RawStdEncoding.DecodeString(encodedSalt)
	if err != nil {
		return false, fmt.Errorf("password: malformed salt: %w", err)
	}

	key, err := base64.RawStdEncoding.DecodeString(encodedKey)
	if err != nil {
		return false, fmt.Errorf("password: malformed key: %w", err)
	}

	if len(key) != keySize {
		return false, errors.New("password: wrong key length")
	}

	got := argon2.IDKey([]byte(password), salt, time, memory, lanes, keySize)

	return subtle.ConstantTimeCompare(got, key) == 1, nil
}
