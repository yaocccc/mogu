package pi

// StorageRoot gives assembly the pinned directory without copying startup
// arguments each time it checks native file authority.
func (d *Driver) StorageRoot() string { return d.cfg.AgentDir }
