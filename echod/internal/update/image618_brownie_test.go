//go:build linux && dot && cannoli && brownie && !laser

package update

import (
	"os"
	"path/filepath"
	"testing"
)

// On a 6.18 Dot 4 with image slots the rootfs key is arm64-brownie618, so no 4.9 or tree-mode manifest entry
// serves it; without the marker the key is what it always was.
func TestTheImageKeyServesOnlyAnImageStore(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good"}, 2*testLEB)
	set(t, &arch, "arm64-brownie")

	image := Manifest{Version: "1.2.3", Rootfs: map[string]Binary{rootfsKey618: r.bin}}
	tree := Manifest{Version: "1.2.3", Rootfs: map[string]Binary{"arm64-brownie": r.bin, "arm-brownie": r.bin}}
	if got := rootfsArch(); got != rootfsKey618 {
		t.Fatalf("rootfsArch with the marker = %q", got)
	}
	if !image.serves(true) || tree.serves(true) {
		t.Errorf("image-mode store: serves image %v, tree %v", image.serves(true), tree.serves(true))
	}

	os.Remove(filepath.Join(r.store, imageMarker))
	if got := rootfsArch(); got != "arm64-brownie" {
		t.Fatalf("rootfsArch without the marker = %q", got)
	}
	if image.serves(true) || !tree.serves(true) {
		t.Errorf("tree-mode store: serves image %v, tree %v", image.serves(true), tree.serves(true))
	}
}
