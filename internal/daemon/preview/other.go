//go:build !unix

package preview

// No file preview without nonblocking, no-follow opens.
const Supported = false

func Read(string, string) (Result, error) {
	return Result{}, ErrNotFound
}
