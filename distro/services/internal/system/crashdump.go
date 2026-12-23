package system

import (
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"strings"
)

// CrashDumps is the part of System that decides whether the kernel saves
// its memory when it crashes.  A dump holds whatever was in memory,
// among it the keys of unlocked home folders, so dumps are off unless
// someone turns them on, and then they're encrypted to a public key
// whose private key stays on another computer.  See dumpon(8).
type CrashDumps interface {
	// CrashDumps says whether crash dumps are saved, and to which key.
	CrashDumps() (CrashDumpSettings, error)
	// SetCrashDumps turns crash dumps on, encrypted to publicKey (PEM),
	// or off when publicKey is "".  It never turns on unencrypted dumps.
	SetCrashDumps(publicKey string) error
}

// CrashDumpSettings say whether crash dumps are saved.
type CrashDumpSettings struct {
	On bool `json:"on"`
	// PublicKey is the PEM public key dumps are encrypted to, or "" for
	// unencrypted dumps (which only a manual rc.conf setting gives).
	PublicKey string `json:"public_key,omitempty"`
}

// DumpKeyFingerprint identifies a public key for people to compare: the
// SHA-256 of its DER encoding, as OpenSSH writes fingerprints.
func DumpKeyFingerprint(publicKey string) string {
	block, _ := pem.Decode([]byte(publicKey))
	if block == nil {
		return ""
	}
	sum := sha256.Sum256(block.Bytes)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// ErrNotDumpKey is a key dumpon(8) can't encrypt dumps to.
var ErrNotDumpKey = errors.New("not an RSA public key in PEM form")

// CheckDumpKey checks that text is one RSA public key in PEM form, of
// at least 2048 bits, which is what dumpon(8) encrypts dumps to, and
// returns it tidied.  Its errors never quote the text.
func CheckDumpKey(text string) (string, error) {
	block, rest := pem.Decode([]byte(strings.TrimSpace(text)))
	if block == nil || block.Type != "PUBLIC KEY" || len(strings.TrimSpace(string(rest))) > 0 {
		return "", ErrNotDumpKey
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return "", ErrNotDumpKey
	}
	rsaKey, ok := key.(*rsa.PublicKey)
	if !ok {
		return "", ErrNotDumpKey
	}
	if rsaKey.N.BitLen() < 2048 {
		return "", errors.New("the key is shorter than 2048 bits")
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: block.Bytes})), nil
}
