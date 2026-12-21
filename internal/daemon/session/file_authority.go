package session

// FileMutation is a backend-validated selection. Implementations must
// recheck the selected file and its contents immediately before changing it.
type FileMutation interface {
	Rename(name string) error
	Delete() error
}
