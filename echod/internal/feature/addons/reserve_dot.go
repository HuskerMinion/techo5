//go:build dot

package addons

import "github.com/HuskerMinion/techo5/echod/internal/update"

// storageReserveMB is the room left free on /data when an add-on is installed or updated on a Dot.
// The Echo Dot 5th gen's /data partition is only 179 MB (~170 MB usable empty, ~118-124 MB free on
// a TECHO5-only unit), so the Show build's 160 MB reserve left no room to install any catalog
// add-on there (#1020).
//
// Dot rootfs tarballs are about 40 MB and no Dot downloads a kernel image. What an update needs on
// /data depends on the layout (echod/internal/update):
//   - Standard A/B layouts (Dot 2, Echo 2, Dot 3, Echo Input, Dot 4, and Dot 5 with TECHO5-only
//     system_a/system_b slot volumes): one copy of the ~40 MB tarball lands on /data
//     (/data/techo5-linux, or /store/techo5/incoming on the same userdata volume on Dot 5), is
//     unpacked to the other slot's volume, and is deleted immediately after.
//   - Dot 5 with Fire OS kept (single-slot in-place layout on the shared 192 MiB UBIFS userdata):
//     the tarball downloads into /store/techo5/incoming and is staged by rename (no second copy),
//     and inPlaceRoom requires both free >= tarball + 8 MiB and
//     free + running - tarball >= unpacked + unpacked/10 + 8 MiB. For a ~40 MB tarball, ~87 MB
//     running slot and ~90 MB unpacked tree, that needs about 60 MB free.
//
// 80 MB covers the ~60 MB in-place requirement with 20 MB of margin for rootfs growth (the tree
// would have to pass about 108 MB unpacked before an in-place update no longer fits), device
// settings and logs, and gives 40 MB of margin over the ~40 MB tarball on A/B Dots, while leaving
// ~38-44 MB usable for add-ons on a TECHO5-only Dot 5.
const storageReserveMB = 80

// deviceStorageReserve is the updater's estimate for this device, where it has one; a variable for tests.
var deviceStorageReserve = update.AddonUpdateReserveMB

// storageReserve is storageReserveMB, except on the 2019 Echo Dot 3rd gen (crumpet): its /data holds about
// 119 MB and it updates by delta, so an add-on there leaves what that delta is estimated to need, with a
// margin. The other Dots keep 80 MB for a full update (#1293).
func storageReserve(path string) int64 {
	if mb, ok := deviceStorageReserve(path); ok && mb > 0 {
		return mb
	}
	return storageReserveMB
}
