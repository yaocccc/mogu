package daemon

// FixturePiBackend builds a single explicit instance for tests that supply
// their own store and executable. Each call returns a fresh, editable row.
func FixturePiBackend(root, bin string) []BackendConfig {
	return []BackendConfig{{ID: "pi", Driver: "pi", Name: "Pi", Enabled: true, Root: root, Bin: bin}}
}
