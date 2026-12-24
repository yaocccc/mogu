//go:build !unix

package fsutil

import "os"

// TrustedDir reports false on platforms without Unix ownership checks.
func TrustedDir(os.FileInfo, bool) bool { return false }

// ResolveTrustedPath fails closed on platforms without Unix ownership checks.
func ResolveTrustedPath(string, bool) (string, error) { return "", ErrUntrusted }

// CheckTrustedRoot fails closed on platforms without Unix ownership checks.
func CheckTrustedRoot(string, bool) (os.FileInfo, string, error) { return nil, "", ErrUntrusted }

// CheckDirOwned fails closed on platforms without Unix ownership checks.
func CheckDirOwned(string) error { return ErrUntrusted }

// RequireOwned fails closed on platforms without Unix ownership checks.
func RequireOwned(os.FileInfo) error { return ErrUntrusted }

// CheckRegularOwned fails closed on platforms without Unix ownership checks.
func CheckRegularOwned(string) (os.FileInfo, error) { return nil, ErrUntrusted }
