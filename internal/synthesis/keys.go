// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis

import (
	"maps"
	"slices"
)

func sortedKeys[V any](values map[string]V) []string { return slices.Sorted(maps.Keys(values)) }
