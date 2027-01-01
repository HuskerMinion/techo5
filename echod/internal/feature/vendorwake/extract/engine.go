package extract

import "errors"

// HoldsEngine is whether the source holds Amazon's wake engine (a Pryon library in lib/), as a Fire OS
// backup or update file does and a word file (wake words alone, vendorwake.WriteWordFile) does not.
// A source it cannot read is taken as holding it, so the copy's own checks report the problem.
func HoldsEngine(fsys FS) bool {
	lim := DefaultStageLimits()
	src, ent, err := resolveInFS(fsys, "lib", lim.MaxDepth, lim.MaxSymlinks)
	if err != nil {
		return !errors.Is(err, ErrNotFound)
	}
	if !ent.Mode.IsDir() {
		return true
	}
	entries, err := fsys.ReadDir(src)
	if err != nil {
		return true
	}
	for _, e := range entries {
		if isSeedLibName(e.Name) {
			return true
		}
	}
	return false
}
