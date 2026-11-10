package engine

import "sort"

type Change struct {
	Key          string
	Kind         string
	Before       int64
	After        int64
	BeforeExists bool
	AfterExists  bool
}

func Diff(before, after State) []Change {
	keys := make(map[string]struct{})

	for key := range before {
		keys[key] = struct{}{}
	}

	for key := range after {
		keys[key] = struct{}{}
	}

	orderedKeys := make([]string, 0, len(keys))

	for key := range keys {
		orderedKeys = append(orderedKeys, key)
	}

	sort.Strings(orderedKeys)

	var changes []Change

	for _, key := range orderedKeys {
		oldValue, oldExists := before[key]
		newValue, newExists := after[key]

		if oldExists && !newExists {
			changes = append(changes, Change{
				Key:          key,
				Kind:         "removed",
				Before:       oldValue,
				BeforeExists: true,
			})
			continue
		}

		if !oldExists && newExists {
			changes = append(changes, Change{
				Key:         key,
				Kind:        "added",
				After:       newValue,
				AfterExists: true,
			})
			continue
		}

		if oldValue != newValue {
			changes = append(changes, Change{
				Key:          key,
				Kind:         "changed",
				Before:       oldValue,
				After:        newValue,
				BeforeExists: true,
				AfterExists:  true,
			})
		}
	}

	return changes
}
