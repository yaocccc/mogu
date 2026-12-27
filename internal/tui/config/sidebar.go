package config

import (
	"cmp"
	"slices"
)

func (a Preferences) SidebarByProject() (bool, error) {
	if err := cmp.Or(a.err, a.raw.SidebarByProject.err); err != nil {
		return false, err
	}
	return a.raw.SidebarByProject.value, nil
}

func SaveSidebarByProject(grouped bool) error {
	return savePref("sidebarByProject", grouped)
}

// ExpandedProjects returns opaque group keys, including any NUL separators.
func (a Preferences) ExpandedProjects() ([]string, error) {
	if err := cmp.Or(a.err, a.raw.ExpandedProjects.err); err != nil {
		return nil, err
	}
	return slices.Clone(a.raw.ExpandedProjects.value), nil
}

func SaveExpandedProjects(keys []string) error {
	return savePref("expandedProjects", keys)
}
