package lane

import "slices"

// Cycle returns one dependency cycle as a path of item IDs, the first repeated at the end, or nil if there is none.
func Cycle(deps map[string][]string) []string {
	const (
		fresh = iota
		active
		done
	)
	state := map[string]int{}
	var stack []string
	var visit func(id string) []string
	visit = func(id string) []string {
		state[id] = active
		stack = append(stack, id)
		for _, d := range deps[id] {
			switch state[d] {
			case active:
				i := slices.Index(stack, d)
				return append(append([]string(nil), stack[i:]...), d)
			case fresh:
				if c := visit(d); c != nil {
					return c
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[id] = done
		return nil
	}
	for _, id := range sortedKeys(deps) {
		if state[id] == fresh {
			if c := visit(id); c != nil {
				return c
			}
		}
	}
	return nil
}

func sortedKeys(m map[string][]string) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}
