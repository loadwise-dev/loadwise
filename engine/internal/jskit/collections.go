// Package jskit holds the JavaScript built-ins whose Go counterparts behave differently, so ported rules read like
// their TypeScript source and produce byte-identical findings. Strings are UTF-8 Go strings; every offset, length and
// ordering in this package is what JavaScript reports for the same text in UTF-16 code units.
//
// Known gap: JavaScript strings may hold lone surrogates; Go strings cannot. Such text is not supported.
package jskit

// Map is a JavaScript Map: it iterates in insertion order. Re-setting a key keeps its position; deleting then setting
// moves it to the end. Like a JavaScript Map, Each visits entries added during the iteration and skips deleted ones.
type Map[K comparable, V any] struct {
	entries    []mapEntry[K, V]
	positions  map[K]int
	deleted    int
	iterations int
}

type mapEntry[K comparable, V any] struct {
	key     K
	value   V
	removed bool
}

func NewMap[K comparable, V any]() *Map[K, V] {
	return &Map[K, V]{positions: map[K]int{}}
}

func (m *Map[K, V]) Set(key K, value V) {
	if position, found := m.positions[key]; found {
		m.entries[position].value = value
		return
	}
	m.positions[key] = len(m.entries)
	m.entries = append(m.entries, mapEntry[K, V]{key: key, value: value})
}

func (m *Map[K, V]) Get(key K) (V, bool) {
	position, found := m.positions[key]
	if !found {
		var zero V
		return zero, false
	}
	return m.entries[position].value, true
}

func (m *Map[K, V]) Has(key K) bool {
	_, found := m.positions[key]
	return found
}

// Delete reports whether the key was present.
func (m *Map[K, V]) Delete(key K) bool {
	position, found := m.positions[key]
	if !found {
		return false
	}
	delete(m.positions, key)
	m.entries[position] = mapEntry[K, V]{removed: true}
	m.deleted++
	m.compact()
	return true
}

func (m *Map[K, V]) Len() int {
	return len(m.positions)
}

func (m *Map[K, V]) Keys() []K {
	keys := make([]K, 0, len(m.positions))
	for _, entry := range m.entries {
		if !entry.removed {
			keys = append(keys, entry.key)
		}
	}
	return keys
}

func (m *Map[K, V]) Values() []V {
	values := make([]V, 0, len(m.positions))
	for _, entry := range m.entries {
		if !entry.removed {
			values = append(values, entry.value)
		}
	}
	return values
}

// Each is map.forEach((value, key) => ...).
func (m *Map[K, V]) Each(visit func(key K, value V)) {
	m.iterations++
	defer func() { m.iterations-- }()
	for position := 0; position < len(m.entries); position++ {
		if entry := m.entries[position]; !entry.removed {
			visit(entry.key, entry.value)
		}
	}
}

// compact drops removed entries once they outnumber the live ones, except while Each walks the slice.
func (m *Map[K, V]) compact() {
	if m.iterations > 0 || m.deleted < 16 || m.deleted < len(m.positions) {
		return
	}
	live := make([]mapEntry[K, V], 0, len(m.positions))
	for _, entry := range m.entries {
		if !entry.removed {
			m.positions[entry.key] = len(live)
			live = append(live, entry)
		}
	}
	m.entries = live
	m.deleted = 0
}

// Set is a JavaScript Set: it iterates in insertion order; re-adding a value keeps its position.
type Set[K comparable] struct {
	members *Map[K, struct{}]
}

func NewSet[K comparable](values ...K) *Set[K] {
	set := &Set[K]{members: NewMap[K, struct{}]()}
	for _, value := range values {
		set.Add(value)
	}
	return set
}

func (s *Set[K]) Add(value K) {
	s.members.Set(value, struct{}{})
}

func (s *Set[K]) Has(value K) bool {
	return s.members.Has(value)
}

// Delete reports whether the value was present.
func (s *Set[K]) Delete(value K) bool {
	return s.members.Delete(value)
}

func (s *Set[K]) Len() int {
	return s.members.Len()
}

func (s *Set[K]) Values() []K {
	return s.members.Keys()
}

// All iterates in insertion order without a snapshot. As with Map.Each,
// new entries are visited and deleted entries are skipped.
func (s *Set[K]) All(yield func(K) bool) {
	members := s.members
	members.iterations++
	defer func() { members.iterations-- }()
	for position := 0; position < len(members.entries); position++ {
		if entry := members.entries[position]; !entry.removed && !yield(entry.key) {
			return
		}
	}
}

// SetOf is the plain set of the names, for tables that are only asked about membership.
func SetOf(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// UnionOf is a new set holding every name of the sets.
func UnionOf(sets ...map[string]bool) map[string]bool {
	union := map[string]bool{}
	for _, set := range sets {
		for name := range set {
			union[name] = true
		}
	}
	return union
}

// AnyItems is the strings as the items of a JSON array.
func AnyItems(values []string) []any {
	items := make([]any, len(values))
	for index, value := range values {
		items[index] = value
	}
	return items
}

// SliceLines is `lines.slice(start, end)` for non-negative offsets.
func SliceLines(lines []string, start int, end int) []string {
	end = min(end, len(lines))
	if start >= end {
		return []string{}
	}
	return lines[start:end]
}
