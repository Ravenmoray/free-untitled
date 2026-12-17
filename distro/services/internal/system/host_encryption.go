package system

import "strings"

func (h *Host) DiskEncryption() (Encryption, error) {
	root, err := h.DatasetFor("/")
	if err != nil {
		return Encryption{}, err
	}
	pool, _, _ := strings.Cut(root, "/")
	e := Encryption{Pool: pool}
	out, err := run("zpool", "status", "-P", pool)
	if err != nil {
		return Encryption{}, err
	}
	e.Devices = parsePoolDevices(out)
	out, err = run("zfs", "get", "-H", "-p", "-r", "-t", "filesystem,volume",
		"-o", "name,property,value", "encryption,keystatus,encryptionroot,mountpoint", pool)
	if err != nil {
		return Encryption{}, err
	}
	e.Datasets = parseEncryptedDatasets(out)
	out, err = run("swapctl", "-l")
	if err != nil {
		return Encryption{}, err
	}
	e.Swap = parseSwap(out)
	return e, nil
}
