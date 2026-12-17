package system

// DiskEncryption reports an unencrypted disk unless SetEncryption said
// otherwise.
func (f *Fake) DiskEncryption() (Encryption, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("encryption", ""); err != nil {
		return Encryption{}, err
	}
	if f.enc == nil {
		return Encryption{Pool: "zroot", Devices: []string{"/dev/ada0p4"}, Swap: []string{"/dev/ada0p3"}}, nil
	}
	return *f.enc, nil
}

// SetEncryption sets what DiskEncryption reports.
func (f *Fake) SetEncryption(e Encryption) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enc = &e
}
