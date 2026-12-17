package system

import (
	"crypto/sha512"
	"crypto/subtle"
	"errors"
	"strconv"
	"strings"
)

// ErrHashFormat is returned for a password hash in a format MatchPassword
// can't check.
var ErrHashFormat = errors.New("the password is stored in a format that can't be checked")

// MatchPassword reports whether password is the one hash was made from.
// It checks SHA-512 crypt ("$6$"), the format FreeBSD uses by default
// (passwd_format=sha512 in login.conf); other formats give ErrHashFormat.
func MatchPassword(hash, password string) (bool, error) {
	if !strings.HasPrefix(hash, "$6$") {
		return false, ErrHashFormat
	}
	got, err := sha512Crypt(password, hash)
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(hash)) == 1, nil
}

const (
	cryptRoundsDefault = 5000
	cryptRoundsMin     = 1000
	cryptRoundsMax     = 999999999
	cryptSaltMax       = 16
)

// sha512Crypt hashes a password with the salt and rounds that setting
// ("$6$[rounds=N$]salt[$hash]") gives, as Ulrich Drepper's SHA-crypt
// specification describes and FreeBSD's crypt(3) does.
func sha512Crypt(password, setting string) (string, error) {
	rest, ok := strings.CutPrefix(setting, "$6$")
	if !ok {
		return "", ErrHashFormat
	}
	rounds, explicit := cryptRoundsDefault, false
	if r, after, ok := strings.Cut(rest, "$"); ok && strings.HasPrefix(r, "rounds=") {
		n, err := strconv.ParseUint(strings.TrimPrefix(r, "rounds="), 10, 64)
		if err != nil {
			return "", ErrHashFormat
		}
		rounds = int(min(max(n, cryptRoundsMin), cryptRoundsMax))
		explicit, rest = true, after
	}
	salt, _, _ := strings.Cut(rest, "$")
	if len(salt) > cryptSaltMax {
		salt = salt[:cryptSaltMax]
	}
	p, s := []byte(password), []byte(salt)

	b := sha512.New()
	b.Write(p)
	b.Write(s)
	b.Write(p)
	sumB := b.Sum(nil)

	a := sha512.New()
	a.Write(p)
	a.Write(s)
	repeatInto(a, sumB, len(p))
	for n := len(p); n > 0; n >>= 1 {
		if n&1 != 0 {
			a.Write(sumB)
		} else {
			a.Write(p)
		}
	}
	sumA := a.Sum(nil)

	dp := sha512.New()
	for range len(p) {
		dp.Write(p)
	}
	pSeq := repeatBytes(dp.Sum(nil), len(p))

	ds := sha512.New()
	for range 16 + int(sumA[0]) {
		ds.Write(s)
	}
	sSeq := repeatBytes(ds.Sum(nil), len(s))

	c := sumA
	for i := range rounds {
		h := sha512.New()
		if i&1 != 0 {
			h.Write(pSeq)
		} else {
			h.Write(c)
		}
		if i%3 != 0 {
			h.Write(sSeq)
		}
		if i%7 != 0 {
			h.Write(pSeq)
		}
		if i&1 != 0 {
			h.Write(c)
		} else {
			h.Write(pSeq)
		}
		c = h.Sum(nil)
	}

	var out strings.Builder
	out.WriteString("$6$")
	if explicit {
		out.WriteString("rounds=" + strconv.Itoa(rounds) + "$")
	}
	out.WriteString(salt)
	out.WriteByte('$')
	for _, t := range sha512CryptOrder {
		cryptB64(&out, c[t[0]], c[t[1]], c[t[2]], 4)
	}
	cryptB64(&out, 0, 0, c[63], 2)
	return out.String(), nil
}

// sha512CryptOrder is the order the digest's bytes are encoded in.
var sha512CryptOrder = [21][3]int{
	{0, 21, 42}, {22, 43, 1}, {44, 2, 23}, {3, 24, 45}, {25, 46, 4},
	{47, 5, 26}, {6, 27, 48}, {28, 49, 7}, {50, 8, 29}, {9, 30, 51},
	{31, 52, 10}, {53, 11, 32}, {12, 33, 54}, {34, 55, 13}, {56, 14, 35},
	{15, 36, 57}, {37, 58, 16}, {59, 17, 38}, {18, 39, 60}, {40, 61, 19},
	{62, 20, 41},
}

const cryptAlphabet = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

func cryptB64(out *strings.Builder, b2, b1, b0 byte, n int) {
	w := uint(b2)<<16 | uint(b1)<<8 | uint(b0)
	for range n {
		out.WriteByte(cryptAlphabet[w&0x3f])
		w >>= 6
	}
}

// repeatInto writes n bytes of sum, repeated as often as needed.
func repeatInto(h interface{ Write([]byte) (int, error) }, sum []byte, n int) {
	for ; n > len(sum); n -= len(sum) {
		h.Write(sum)
	}
	h.Write(sum[:n])
}

// repeatBytes returns n bytes of sum, repeated as often as needed.
func repeatBytes(sum []byte, n int) []byte {
	out := make([]byte, 0, n)
	for len(out) < n {
		out = append(out, sum[:min(len(sum), n-len(out))]...)
	}
	return out
}
