package config

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"

	"github.com/yaocccc/mogu/internal/statefile"
)

// The per-host limit also fits a single sessions.list logicalIds request.
const activeLimit = 200

type activeState map[string]map[string]int64

func (s Store) readActive() (string, activeState, error) {
	path, err := s.clientPath("tui-active.json")
	if err != nil {
		return "", nil, err
	}
	state := activeState{}
	if err := decodePrefs(path, &state); err != nil {
		return "", nil, err
	}
	if state == nil {
		state = activeState{}
	}
	return path, state, nil
}

func trimActive(rows map[string]int64) {
	delete(rows, "")
	if len(rows) <= activeLimit {
		return
	}
	ids := slices.SortedFunc(maps.Keys(rows), func(a, b string) int {
		return cmp.Or(cmp.Compare(rows[b], rows[a]), cmp.Compare(a, b))
	})
	for _, id := range ids[activeLimit:] {
		delete(rows, id)
	}
}

// ActiveSessions reads an atomic snapshot. Keys are canonical DaemonAliasKeys.
func ActiveSessions(key string) map[string]int64 { return (Store{}).ActiveSessions(key) }

func (s Store) ActiveSessions(key string) map[string]int64 {
	if key == "" {
		return nil
	}
	_, state, _ := s.readActive()
	rows := state[key]
	trimActive(rows)
	return rows
}

// UpdateActive applies only membership changes under the preferences lock.
// Never rewrite another TUI's additions or replay our unchanged rows.
func UpdateActive(key string, add map[string]int64, remove ...string) error {
	return (Store{}).UpdateActive(key, add, remove...)
}

func (s Store) UpdateActive(key string, add map[string]int64, remove ...string) error {
	if key == "" || len(add)+len(remove) == 0 {
		return nil
	}
	return s.editActive(key, func(rows map[string]int64) {
		for _, id := range remove {
			delete(rows, id)
		}
		maps.Copy(rows, add)
	})
}

// ValidateActive handles a sessions.list response that may race a close or reopen in another TUI.
// Refresh or remove only entries that still match our startup snapshot.
func ValidateActive(key string, before, verified map[string]int64) error {
	return (Store{}).ValidateActive(key, before, verified)
}

func (s Store) ValidateActive(key string, before, verified map[string]int64) error {
	return s.editActive(key, func(rows map[string]int64) {
		for id, at := range before {
			if current, ok := rows[id]; !ok || current != at {
				continue
			}
			if modified, ok := verified[id]; ok {
				rows[id] = modified
			} else {
				delete(rows, id)
			}
		}
	})
}

func (s Store) editActive(key string, edit func(map[string]int64)) error {
	return s.editPreferences(func() error {
		path, state, err := s.readActive()
		if err != nil {
			return err
		}
		rows := state[key]
		if rows == nil {
			rows = map[string]int64{}
		}
		before := maps.Clone(rows)
		edit(rows)
		if maps.Equal(before, rows) {
			return nil
		}
		trimActive(rows)
		if len(rows) == 0 {
			delete(state, key)
		} else {
			state[key] = rows
		}
		data, err := json.Marshal(state)
		if err != nil {
			return err
		}
		return statefile.WriteOptions{Pattern: "tui-active.json.*", ExactMode: true}.Write(path, append(data, '\n'))
	})
}
