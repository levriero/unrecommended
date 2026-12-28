package password_test

import (
	"strings"
	"testing"

	"github.com/levriero/unrecommended/internal/password"
)

const opensslHash = "$argon2id$v=19$m=65536,t=3,p=4$c29tZXNhbHQxMjM0NTY3OA$ZNOIrrAHtmQzbCNX391HxJY0DBLY7ofdM/Ba6SOqVxg"

func TestMatches(t *testing.T) {
	const secret = "correct horse battery 🔋"

	hash := password.Hash(secret)
	if strings.Contains(hash, secret) || hash == password.Hash(secret) {
		t.Errorf("Hash() = %q, want a salted hash", hash)
	}

	for _, tt := range []struct {
		name, hash, password string
		want                 bool
	}{
		{"same password", hash, secret, true},
		{"different password", hash, "correct horse battery", false},
		{"empty password", hash, "", false},
		{"OpenSSL's hash with other settings", opensslHash, "password", true},
	} {
		if got, err := password.Matches(tt.hash, tt.password); err != nil || got != tt.want {
			t.Errorf("%s: Matches() = %t, %v, want %t", tt.name, got, err, tt.want)
		}
	}
}

func TestMatchesRejectsMalformedHashes(t *testing.T) {
	hash := password.Hash("secret")

	for _, malformed := range []string{
		"",
		"secret",
		strings.Replace(hash, "argon2id", "argon2i", 1),
		strings.Replace(hash, "t=2", "t=0", 1),
		strings.Replace(hash, "p=1", "p=0", 1),
		strings.Replace(hash, "v=19", "v=16", 1),
		hash[:strings.LastIndex(hash, "$")+1],
		hash[:len(hash)-4],
		hash + "!",
		strings.Replace(hash, "p=1", "p=1junk", 1),
		strings.Replace(hash, "p=1", "p=1$extra", 1),
	} {
		if ok, err := password.Matches(malformed, "secret"); err == nil || ok {
			t.Errorf("Matches(%q) = %t, %v, want an error", malformed, ok, err)
		}
	}
}
