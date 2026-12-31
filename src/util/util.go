// Package util has small helpers that the other packages share.
package util

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
)

func Exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// WriteFile replaces path atomically, readable only by this user.
func WriteFile(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func Short(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func Hash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:6])
}
