//go:build !unix

package store

import "os"

func resolveTrustedPath(string) (string, error)     { return "", ErrOwnership }
func checkRoot(string) error                        { return ErrOwnership }
func checkRegularOwned(string) (os.FileInfo, error) { return nil, ErrOwnership }
func CheckDirOwned(string) error                    { return ErrOwnership }
func ReadRegularFile(string, int64) ([]byte, error) { return nil, ErrOwnership }
