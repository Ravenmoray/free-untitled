package system

func (f *Fake) CrashDumps() (CrashDumpSettings, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dumpKey == "" {
		return CrashDumpSettings{}, nil
	}
	return CrashDumpSettings{On: true, PublicKey: f.dumpKey}, nil
}

func (f *Fake) SetCrashDumps(publicKey string) error {
	if err := f.fail("SetCrashDumps", ""); err != nil {
		return err
	}
	if publicKey != "" {
		key, err := CheckDumpKey(publicKey)
		if err != nil {
			return err
		}
		publicKey = key
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dumpKey = publicKey
	return nil
}
