//go:build !windows

package sshkeys

import "os"

// restrictToOwner оставляет доступ к файлу только владельцу.
func restrictToOwner(path string) error { return os.Chmod(path, 0o600) }
