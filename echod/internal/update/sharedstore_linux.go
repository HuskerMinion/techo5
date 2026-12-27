package update

import "path/filepath"

// SharesStorageWithFireOS is whether this Echo was installed beside Fire OS on a board that can also give
// both of TECHO5's systems volumes of their own: there they share the data partition with the add-ons, and
// with what Fire OS keeps on it, so little room is left.
func SharesStorageWithFireOS() bool {
	if !inPlaceBoard || inPlaceGuide().oneCopy || imageMode() {
		return false
	}
	root := storeRoot()
	return !absent(filepath.Join(root, ".techo5-store")) && absent(filepath.Join(root, "slot-volumes")) &&
		!mountedAt(filepath.Join(root, "slots", "a")) && !mountedAt(filepath.Join(root, "slots", "b"))
}
