// Package homekey keeps the key an encrypted home folder opens with.
//
// Each encrypted home folder has a random folder key, and ZFS encrypts
// the folder with it (as its passphrase, in hexadecimal; see
// Passphrase).  The folder key itself is kept in a key file, locked two
// ways: with its owner's password, and with a recovery key that is shown
// to them once, to write down.  Either opens it.
//
// Changing the password locks the same folder key with the new one, so
// the recovery key keeps working.  Only the recovery key's public half
// is kept, so the folder key can be sealed to it again without anyone
// typing it in, but only the recovery key itself opens it.
//
// The key file holds no secret that opens the folder without the
// password or the recovery key, but the password lock can be attacked
// by guessing passwords, so it's readable by root only.
package homekey

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// KeySize is the size of a folder key in bytes.
const KeySize = 32

// DefaultIterations is how many rounds of PBKDF2-SHA256 lock a folder
// key with a password, as OWASP recommends for it.
const DefaultIterations = 600_000

var (
	// ErrWrongPassword means the password doesn't open the key file.
	ErrWrongPassword = errors.New("the password doesn't open the home folder's key")
	// ErrWrongRecoveryKey means the recovery key isn't this key file's.
	ErrWrongRecoveryKey = errors.New("the recovery key doesn't open the home folder's key")
	// ErrNoRecoveryKey means the key file has no recovery key.
	ErrNoRecoveryKey = errors.New("the home folder has no recovery key")
)

// FormatError says what's wrong with something typed as a recovery key.
type FormatError struct{ Reason string }

func (e *FormatError) Error() string { return "that isn't a recovery key: " + e.Reason }

const version = 1

// File is a home folder's key file.
type File struct {
	Version int `json:"version"`
	// User is the account the folder belongs to.  Both locks are bound
	// to it, so one account's can't be passed off as another's.
	User     string        `json:"user"`
	Password PasswordLock  `json:"password"`
	Recovery *RecoveryLock `json:"recovery,omitempty"`
}

// PasswordLock is the folder key, locked with a key derived from the
// password with PBKDF2-SHA256, with AES-256-GCM.
type PasswordLock struct {
	KDF        string `json:"kdf"`
	Iterations int    `json:"iterations"`
	Salt       []byte `json:"salt"`
	Nonce      []byte `json:"nonce"`
	Key        []byte `json:"key"`
}

// RecoveryLock is the folder key, sealed to the recovery key's X25519
// public key: a key agreed between it and a key made for the purpose,
// through HKDF-SHA256, locks it with AES-256-GCM.
type RecoveryLock struct {
	Public    []byte `json:"public"`
	Ephemeral []byte `json:"ephemeral"`
	Nonce     []byte `json:"nonce"`
	Key       []byte `json:"key"`
	// Made is when the recovery key was made.
	Made time.Time `json:"made,omitzero"`
	// Checked is when its owner last showed they have it: they typed
	// its end back as it was shown, or typed all of it in.  A key
	// that hasn't been checked may have been written down wrongly.
	Checked time.Time `json:"checked,omitzero"`
}

// How soon a recovery key is to be checked: one that hasn't been, a day
// after it was made, so a mistake is found while the password still
// works; one that has been, every half year, so a lost one is replaced.
const (
	CheckUncheckedAfter = 24 * time.Hour
	CheckAgainAfter     = 182 * 24 * time.Hour
)

// CheckDue says whether the recovery key is to be checked by now.
func (r *RecoveryLock) CheckDue(now time.Time) bool {
	if r.Checked.IsZero() {
		// Without Made, from before it was kept, at once.
		return now.Sub(r.Made) >= CheckUncheckedAfter
	}
	return now.Sub(r.Checked) >= CheckAgainAfter
}

// NewKey makes a random folder key.
func NewKey() ([]byte, error) {
	k := make([]byte, KeySize)
	_, err := rand.Read(k)
	return k, err
}

// Passphrase is the ZFS passphrase for a folder key.
func Passphrase(key []byte) string {
	return hex.EncodeToString(key)
}

// New makes a key file for user's folder key, locked with password and
// sealed to the recovery key whose public half is recoveryPublic.
func New(user string, key []byte, password string, iterations int, recoveryPublic []byte) (*File, error) {
	f := &File{Version: version, User: user}
	if err := f.SetPassword(key, password, iterations); err != nil {
		return nil, err
	}
	if err := f.SetRecovery(key, recoveryPublic); err != nil {
		return nil, err
	}
	return f, nil
}

// SetPassword locks the folder key with a new password, in place of the
// old one.
func (f *File) SetPassword(key []byte, password string, iterations int) error {
	if len(key) != KeySize {
		return fmt.Errorf("a folder key is %d bytes, not %d", KeySize, len(key))
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	kek, err := pbkdf2.Key(sha256.New, password, salt, iterations, 32)
	if err != nil {
		return err
	}
	nonce, sealed, err := seal(kek, key, f.aad("password"))
	if err != nil {
		return err
	}
	f.Password = PasswordLock{KDF: "pbkdf2-sha256", Iterations: iterations, Salt: salt, Nonce: nonce, Key: sealed}
	return nil
}

// SetRecovery seals the folder key to a new recovery key, in place of the
// old one, which stops opening it.
func (f *File) SetRecovery(key []byte, recoveryPublic []byte) error {
	if len(key) != KeySize {
		return fmt.Errorf("a folder key is %d bytes, not %d", KeySize, len(key))
	}
	pub, err := ecdh.X25519().NewPublicKey(recoveryPublic)
	if err != nil {
		return err
	}
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	kek, err := recoveryKEK(eph, pub, eph.PublicKey().Bytes(), pub.Bytes())
	if err != nil {
		return err
	}
	nonce, sealed, err := seal(kek, key, f.aad("recovery"))
	if err != nil {
		return err
	}
	f.Recovery = &RecoveryLock{Public: pub.Bytes(), Ephemeral: eph.PublicKey().Bytes(), Nonce: nonce, Key: sealed,
		Made: time.Now().UTC().Truncate(time.Second)}
	return nil
}

// CheckRecovery records that recoveryKey, typed in in full, opens the
// folder key, at the time given.  A wrong one gives ErrWrongRecoveryKey
// or a *FormatError.
func (f *File) CheckRecovery(recoveryKey string, at time.Time) error {
	key, err := f.Recover(recoveryKey)
	if err != nil {
		return err
	}
	clear(key)
	f.Recovery.Checked = at.UTC().Truncate(time.Second)
	return nil
}

// Unlock opens the folder key with the password.
func (f *File) Unlock(password string) ([]byte, error) {
	p := f.Password
	if p.KDF != "pbkdf2-sha256" || p.Iterations < 1 {
		return nil, fmt.Errorf("the key file locks the key in a way this doesn't know (%q)", p.KDF)
	}
	kek, err := pbkdf2.Key(sha256.New, password, p.Salt, p.Iterations, 32)
	if err != nil {
		return nil, err
	}
	key, err := open(kek, p.Nonce, p.Key, f.aad("password"))
	if err != nil {
		return nil, ErrWrongPassword
	}
	return key, nil
}

// Recover opens the folder key with the recovery key.
func (f *File) Recover(recoveryKey string) ([]byte, error) {
	if f.Recovery == nil {
		return nil, ErrNoRecoveryKey
	}
	priv, err := recoveryPrivate(recoveryKey)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare(priv.PublicKey().Bytes(), f.Recovery.Public) != 1 {
		return nil, ErrWrongRecoveryKey
	}
	eph, err := ecdh.X25519().NewPublicKey(f.Recovery.Ephemeral)
	if err != nil {
		return nil, err
	}
	kek, err := recoveryKEK(priv, eph, f.Recovery.Ephemeral, f.Recovery.Public)
	if err != nil {
		return nil, err
	}
	key, err := open(kek, f.Recovery.Nonce, f.Recovery.Key, f.aad("recovery"))
	if err != nil {
		return nil, ErrWrongRecoveryKey
	}
	return key, nil
}

func (f *File) aad(lock string) []byte {
	return []byte("untitled home folder key v1 " + lock + " " + f.User)
}

// recoveryKEK derives the key that locks the folder key from the X25519
// agreement between priv and peer, one of which is the recovery key and
// the other the key made for the purpose.  Both public halves go into
// it.
func recoveryKEK(priv *ecdh.PrivateKey, peer *ecdh.PublicKey, eph, recovery []byte) ([]byte, error) {
	shared, err := priv.ECDH(peer)
	if err != nil {
		return nil, err
	}
	salt := append(append([]byte{}, eph...), recovery...)
	return hkdf.Key(sha256.New, shared, salt, "untitled home folder recovery v1", 32)
}

func seal(kek, plain, aad []byte) (nonce, sealed []byte, err error) {
	aead, err := newGCM(kek)
	if err != nil {
		return nil, nil, err
	}
	nonce = make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	return nonce, aead.Seal(nil, nonce, plain, aad), nil
}

func open(kek, nonce, sealed, aad []byte) ([]byte, error) {
	aead, err := newGCM(kek)
	if err != nil {
		return nil, err
	}
	if len(nonce) != aead.NonceSize() {
		return nil, errors.New("bad nonce")
	}
	plain, err := aead.Open(nil, nonce, sealed, aad)
	if err == nil && len(plain) != KeySize {
		err = errors.New("bad key size")
	}
	return plain, err
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Recovery keys are 120 random bits, written as 24 characters of
// Crockford's base32, which leaves out I, L, O and U, in groups of four:
// 7KQ2-M9XD-...
const (
	recoveryAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	recoveryBytes    = 15
	recoveryChars    = recoveryBytes * 8 / 5
)

// NewRecoveryKey makes a recovery key, and returns it with its public
// half, which is all that's kept.
func NewRecoveryKey() (recoveryKey string, public []byte, err error) {
	raw := make([]byte, recoveryBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, err
	}
	recoveryKey = formatRecovery(raw)
	priv, err := recoveryPrivate(recoveryKey)
	if err != nil {
		return "", nil, err
	}
	return recoveryKey, priv.PublicKey().Bytes(), nil
}

// RecoveryPublic returns a recovery key's public half.
func RecoveryPublic(recoveryKey string) ([]byte, error) {
	priv, err := recoveryPrivate(recoveryKey)
	if err != nil {
		return nil, err
	}
	return priv.PublicKey().Bytes(), nil
}

func recoveryPrivate(recoveryKey string) (*ecdh.PrivateKey, error) {
	raw, err := parseRecovery(recoveryKey)
	if err != nil {
		return nil, err
	}
	seed, err := hkdf.Key(sha256.New, raw, nil, "untitled home recovery key v1", 32)
	if err != nil {
		return nil, err
	}
	return ecdh.X25519().NewPrivateKey(seed)
}

func formatRecovery(raw []byte) string {
	var b strings.Builder
	var acc uint32
	bits := 0
	n := 0
	for _, c := range raw {
		acc = acc<<8 | uint32(c)
		bits += 8
		for bits >= 5 {
			bits -= 5
			if n > 0 && n%4 == 0 {
				b.WriteByte('-')
			}
			b.WriteByte(recoveryAlphabet[(acc>>bits)&31])
			n++
		}
	}
	return b.String()
}

// RecoveryKeyEndsWith reports whether typed, read as parseRecovery reads
// a recovery key, is the last groups groups of recoveryKey: what someone
// types to show they've written a new recovery key down.
func RecoveryKeyEndsWith(recoveryKey, typed string, groups int) bool {
	want := recoverySymbols(recoveryKey)
	n := groups * 4
	return n > 0 && len(want) >= n && recoverySymbols(typed) == want[len(want)-n:]
}

// recoverySymbols is s as recovery key symbols: upper case, without
// dashes and spaces, O read as 0 and I or L as 1.
func recoverySymbols(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		switch {
		case r == '-' || r == ' ' || r == '\t':
			continue
		case r == 'O':
			r = '0'
		case r == 'I' || r == 'L':
			r = '1'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// parseRecovery reads a recovery key as people type it: in any case,
// with or without dashes and spaces, and with O for 0 and I or L for 1.
func parseRecovery(s string) ([]byte, error) {
	var syms []byte
	for _, r := range recoverySymbols(s) {
		i := strings.IndexRune(recoveryAlphabet, r)
		if i < 0 {
			return nil, &FormatError{Reason: fmt.Sprintf("it has %q in it", r)}
		}
		syms = append(syms, byte(i))
	}
	if len(syms) != recoveryChars {
		return nil, &FormatError{Reason: fmt.Sprintf("it has %d letters and digits, not %d", len(syms), recoveryChars)}
	}
	raw := make([]byte, 0, recoveryBytes)
	var acc uint32
	bits := 0
	for _, v := range syms {
		acc = acc<<5 | uint32(v)
		bits += 5
		if bits >= 8 {
			bits -= 8
			raw = append(raw, byte(acc>>bits))
		}
	}
	return raw, nil
}

// Read reads a key file.
func Read(path string) (*File, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f File
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if f.Version != version {
		return nil, fmt.Errorf("%s is a version %d key file, which this doesn't know", path, f.Version)
	}
	return &f, nil
}

// Write writes a key file so that a power cut leaves either the old one
// or the new one, readable by root only, in a folder only root can open.
func Write(path string, f *File) error {
	if f == nil || f.Version != version {
		return errors.New("that isn't a key file to write")
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	tmp := path + ".new"
	os.Remove(tmp)
	w, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	if err == nil {
		err = w.Sync()
	}
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}
