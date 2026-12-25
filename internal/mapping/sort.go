package mapping

import "slices"

// sortLarge is a stable sort for rows of a few hundred bytes. It sorts
// positions and then moves every row once, straight to its place, where
// sort.SliceStable swaps whole rows many times over.
func sortLarge[T any](rows []T, less func(a, b *T) bool) {
	from := make([]int32, len(rows))
	for i := range from {
		from[i] = int32(i)
	}
	slices.SortFunc(from, func(x, y int32) int {
		switch {
		case less(&rows[x], &rows[y]):
			return -1
		case less(&rows[y], &rows[x]):
			return 1
		}
		return int(x - y) // equal rows keep their order
	})
	// from[i] is where the row for place i stands. Follow each cycle of the
	// permutation with one row in hand, so no second copy is needed.
	const placed = -1
	for start := range from {
		if from[start] == placed {
			continue
		}
		inHand, at := rows[start], start
		for {
			next := int(from[at])
			from[at] = placed
			if next == start {
				rows[at] = inHand
				break
			}
			rows[at] = rows[next]
			at = next
		}
	}
}
