package boot

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"sync"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
)

// ringDarkFile exists if every ring effect is None. The Dot's boot.sh (techo5-dot) runs before echod and has no
// parser for the settings, so it checks this file before it turns the boot light on.
var ringDarkFile = "/data/techo5-linux/ring-dark"

// keepRingDarkFile updates ringDarkFile now, and after each change of a ring effect.
func keepRingDarkFile() {
	if !led.HasRing {
		return
	}
	// One at a time, reading the settings inside: two saves at once must not leave the older one's answer.
	var mu sync.Mutex
	update := func() {
		mu.Lock()
		defer mu.Unlock()
		writeRingDarkFile(wakeword.RingEffectsNone(config.Get()))
	}
	update()
	component.EffectSaved.Listen(func(struct{}) { update() })
}

func writeRingDarkFile(dark bool) {
	_, err := os.Stat(ringDarkFile)
	if exists := err == nil; exists == dark {
		return
	}
	if dark {
		err = os.WriteFile(ringDarkFile, nil, 0o600)
	} else {
		err = os.Remove(ringDarkFile)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Error("updating the ring-dark file failed", "dark", dark, "err", err)
	}
}
