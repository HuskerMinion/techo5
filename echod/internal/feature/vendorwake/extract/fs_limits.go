package extract

// fsSplitPathBounded splits a slash-separated path into non-empty components,
// returning exceeded=true immediately if more than maxParts components exist.
// This bounds temporary slice allocations before depth limits are checked.
func fsSplitPathBounded(p string, maxParts int) (parts []string, exceeded bool) {
	if p == "" {
		return nil, false
	}
	start := 0
	for i := 0; i <= len(p); i++ {
		if i == len(p) || p[i] == '/' {
			if i > start {
				if len(parts) >= maxParts {
					return nil, true
				}
				parts = append(parts, p[start:i])
			}
			start = i + 1
		}
	}
	return parts, false
}
