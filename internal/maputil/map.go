// Package maputil supports lazy per-session and per-tab maps.
package maputil

// Put allocates on the first write. The caller still owns synchronization.
func Put[K comparable, V any](m *map[K]V, key K, value V) {
	if *m == nil {
		*m = make(map[K]V)
	}
	(*m)[key] = value
}
