package system

import (
	"errors"
	"testing"
)

// The first two are the SHA-crypt specification's own examples; all were
// checked with "openssl passwd -6".
var sha512Vectors = []struct{ password, hash string }{
	{"Hello world!", "$6$saltstring$svn8UoSVapNtMuq1ukKS4tPQd8iKwSMHWjl/O817G3uBnIFNjnQJuesI68u4OTLiBFdcbYEdFCoEOfaS35inz1"},
	{"Hello world!", "$6$rounds=10000$saltstringsaltst$OW1/O6BYHV6BcXZu8QVeXbDWra3Oeqh0sbHbbMCVNSnCM/UrjmM0Dp8vOuZeHBy/YTBmSK6H9qs/y3RnOaw5v."},
	{"correct horse battery", "$6$Ab.9/xyzABCD1234$Z5/noK02IbNn7Epn3upJfqp7FGy2c3.xiXp5zgeThTUGRHaOz3RVNhrAtjrepwzU9mbNq/MJz7q/33sik8oI11"},
	{"x", "$6$rounds=1000$short$OcyCC7WtUReIOT8ORK5pUhNxYIwUN0LakZfYfzAxTg7SpeLqXz0zTUDorrk/BkgMFz5rM/jCwDRTi/2WclkE/."},
}

func TestSHA512Crypt(t *testing.T) {
	for _, v := range sha512Vectors {
		got, err := sha512Crypt(v.password, v.hash)
		if err != nil || got != v.hash {
			t.Errorf("sha512Crypt(%q) = %q, %v; want %q", v.password, got, err, v.hash)
		}
		if ok, err := MatchPassword(v.hash, v.password); !ok || err != nil {
			t.Errorf("MatchPassword(%q, %q) = %v, %v", v.hash, v.password, ok, err)
		}
		if ok, _ := MatchPassword(v.hash, v.password+" "); ok {
			t.Errorf("MatchPassword(%q) matched a wrong password", v.hash)
		}
	}
	// The salt is cut at 16 characters, as the second vector shows.
	got, _ := sha512Crypt("Hello world!", "$6$rounds=10000$saltstringsaltstring")
	if got != sha512Vectors[1].hash {
		t.Errorf("long salt: got %q", got)
	}
}

func TestMatchPasswordFormats(t *testing.T) {
	for _, hash := range []string{"", "*", "*LOCKED*$6$x$y", "$2b$10$abc", "$1$salt$hash"} {
		if ok, err := MatchPassword(hash, "anything"); ok || !errors.Is(err, ErrHashFormat) {
			t.Errorf("MatchPassword(%q) = %v, %v; want ErrHashFormat", hash, ok, err)
		}
	}
}
