package system

func (f *Fake) SSHKeys(name string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.sshKeys[name]...), nil
}

func (f *Fake) SetSSHKeys(name string, lines []string) error {
	if err := f.fail("SetSSHKeys", name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(lines) == 0 {
		delete(f.sshKeys, name)
	} else {
		f.sshKeys[name] = append([]string(nil), lines...)
	}
	return nil
}

func (f *Fake) SSHHomeFile(name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sshHomeFiles[name], nil
}

func (f *Fake) SetSSHHomeFile(name, path string) error {
	if err := f.fail("SetSSHHomeFile", name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if path == "" {
		delete(f.sshHomeFiles, name)
	} else {
		f.sshHomeFiles[name] = path
	}
	return nil
}
