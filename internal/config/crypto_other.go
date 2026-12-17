//go:build !windows

package config

func sealKeyBytes(raw []byte) ([]byte, error) {
	return raw, nil
}

func unsealKeyBytes(stored []byte) ([]byte, error) {
	return stored, nil
}
