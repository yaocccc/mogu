package plugin

import (
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"unicode"
)

// Info separates the saved preference from the live VM and source. A readable
// source need not compile: listing never executes or validates Lua.
type Info struct {
	ID, Name, Description, DescriptionZh string
	Enabled, Active, Available           bool
	// Usage marks a plugin that consumes usage data: a standalone "@usage"
	// tag in its source header, or a live VM subscribed to usage.
	Usage bool
}

// Limit both directory traversal and total source bytes read. Configured and
// active IDs are always included, even if absent from the directory batch.
const maxDiscoveryEntries = 256

// List includes safe local entry points plus configured or live IDs without a usable source.
func (m *Manager) List(configured []string) ([]Info, error) {
	if err := ValidateIDs(configured); err != nil {
		return nil, err
	}
	ids := make(map[string]Info)
	for _, id := range configured {
		ids[id] = Info{Enabled: true}
	}
	usage := m.usageSubscribers()
	for _, id := range m.IDs() {
		info := ids[id]
		info.Active = true
		info.Usage = usage[id]
		ids[id] = info
	}
	// A missing or unsafe directory still permits disabling a saved plugin.
	root, err := pluginRoot(m.dir)
	if err == nil {
		defer root.Close()
		dir, err := root.Open(".")
		if err != nil {
			return nil, errors.New("cannot list plugin directory")
		}
		entries, err := dir.ReadDir(maxDiscoveryEntries)
		dir.Close()
		if err != nil && err != io.EOF {
			return nil, errors.New("cannot list plugin directory")
		}
		for _, e := range entries {
			id, file := strings.CutSuffix(e.Name(), ".lua")
			if (!file && !e.IsDir()) || !validID.MatchString(id) {
				continue
			}
			if _, ok := ids[id]; !ok {
				ids[id] = Info{}
			}
		}
	}
	list := make([]Info, 0, len(ids))
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		info := ids[id]
		info.ID, info.Name = id, id
		if root != nil {
			if src, err := readSource(root, id); err == nil {
				info.Available = true
				info.metadata(src)
			}
		}
		if info.Available || info.Enabled || info.Active {
			list = append(list, info)
		}
	}
	return list, nil
}

// Only standalone tags in the initial line comments count. Ignore malformed
// values rather than displaying partial escapes, invalid UTF-8 or bidi marks.
func (info *Info) metadata(src []byte) {
	for raw := range strings.SplitSeq(string(src), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		comment, ok := strings.CutPrefix(line, "--")
		if !ok || strings.HasPrefix(comment, "[") {
			break
		}
		comment = strings.TrimSpace(comment)
		if comment == "@usage" {
			info.Usage = true
			continue
		}
		i := strings.IndexAny(comment, " \t")
		if i < 0 {
			continue
		}
		value := strings.TrimSpace(comment[i:])
		if value == "" || !validText(value, 512) || strings.IndexFunc(value, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
			continue
		}
		switch comment[:i] {
		case "@name":
			if len(value) <= 96 {
				info.Name = value
			}
		case "@description":
			info.Description = value
		case "@descriptionZh":
			info.DescriptionZh = value
		}
	}
}
