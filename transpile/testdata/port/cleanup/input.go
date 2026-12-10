package p

import (
	"fmt"
	"os"
)

// fmt больше не нужен после перевода обёрток; var err error уходит
func read(p string) ([]byte, error) {
	var err error
	var b []byte
	b, err = os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}
	return b, nil
}

func write(p string, b []byte) error {
	if err := os.WriteFile(p, b, 0o644); err != nil { // запись на диск
		return fmt.Errorf("write: %w", err)
	}
	return nil
}

func remove(p string) error {
	err := os.Remove(p)
	if err != nil {
		switch {
		case os.IsNotExist(err):
			return nil
		default:
			return err
		}
	}
	return nil
}
