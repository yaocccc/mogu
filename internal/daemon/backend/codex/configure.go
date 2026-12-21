package codex

// StorageRoot returns the native scope's pinned path for duplicate detection
// and preview exclusion, without resolving a configured symlink again.
func (d *Driver) StorageRoot() string { return d.scope.Root() }
