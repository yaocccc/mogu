package term

import "os"

// pty.StartWithSize already returns ErrUnsupported on Windows.
func pollable(master *os.File) (*os.File, error) { return master, nil }
