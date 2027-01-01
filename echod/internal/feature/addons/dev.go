package addons

import (
	"log/slog"
	"os"
	"path/filepath"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// DevRoot is the folder for add-ons the owner put on the device by hand to try (declared in
// root_panel.go and root_other.go): on a Panel, in the app's files folder, where a .wasm and its
// addon.json can be dropped with no root and no catalog entry. Each is a folder of its own —
//
//	addons-dev/<id>/addon.json   the manifest, read as the catalog's pinned one is
//	addons-dev/<id>/<program>    the program its command names, beside it
//
// — and is loaded as an installed add-on is: the same supervisor, the same card, the same API
// grant, the same log. What it asks for is what its manifest says it asks for: putting the folder
// there is the owner's agreement to it, and there is no box to tick for a file the owner copied in
// themselves. It is not the catalog: nothing is downloaded, nothing is pinned, nothing is updated,
// and on a Panel only wasm runs, since nothing else can run there. docs/addons-panel.md.
//
// The dev folder is a Panel thing only (loadDev): a dev add-on runs with the daemon's own uid, and
// on an Echo that is root — with no signature check and no consent card, and with keep() killing
// every process of that uid around each start, the daemon's own included.

// loadDev reads the dev folder, after the installed add-ons and before any is started. A folder
// whose addon.json does not read is left alone and said in the log, as an installed one's is; a
// folder whose id clashes with an installed add-on is skipped — what the manager installed wins,
// and the log says so.
func (m *Manager) loadDev() {
	if !wasmHost {
		// Only on a Panel: a dev add-on is given the daemon's uid, which on an Echo is 0, and
		// keep() kills every process of the add-on's uid before each start and after each exit
		// — on root that is sshd, echod and the rest, and the device would restart its daemon
		// until the folder was gone. A Panel has no root to lose: the module runs inside the
		// daemon under the runtime's cap, and none of that is in play (wasm_panel.go).
		return
	}
	entries, err := os.ReadDir(DevRoot)
	if err != nil {
		return // no dev folder: nothing to do
	}
	for _, e := range entries {
		if !e.IsDir() || !catalog.ValidID(e.Name()) {
			continue
		}
		id := e.Name()
		dir := filepath.Join(DevRoot, id)
		mb, err := os.ReadFile(filepath.Join(dir, "addon.json"))
		if err != nil {
			if !os.IsNotExist(err) {
				slog.Warn("addons: a dev add-on's addon.json does not read", "id", id, "err", err)
			}
			continue
		}
		man, err := catalog.ParseManifest(mb)
		if err != nil {
			slog.Warn("addons: a dev add-on's addon.json does not read; not started", "id", id, "err", err)
			continue
		}
		if man.ID != id {
			slog.Warn("addons: a dev add-on's addon.json is another one's; not started", "id", id, "says", man.ID)
			continue
		}
		if man.Root {
			slog.Warn("addons: a dev add-on asks to run as root, which this device cannot do; not started", "id", id)
			continue
		}
		st, err := os.Stat(filepath.Join(dir, man.Command[0]))
		if err != nil {
			slog.Warn("addons: a dev add-on's program is not beside its addon.json; not started", "id", id, "program", man.Command[0])
			continue
		}
		if st.Size() > int64(maxModuleMB)<<20 {
			slog.Warn("addons: a dev add-on's module is bigger than the Panel runs; not started",
				"id", id, "mb", st.Size()>>20, "max_mb", maxModuleMB)
			continue
		}
		m.mu.Lock()
		_, installed := m.addons[id]
		m.mu.Unlock()
		if installed {
			slog.Warn("addons: a dev add-on shares its id with an installed one; the installed one runs", "id", id)
			continue
		}
		a := &addon{
			rec: record{ID: id, Version: man.Version, Name: id, Author: "local",
				UID: uint32(os.Getuid()), Enabled: true, Agreed: asksOf(man)},
			man:   man,
			state: StateStopped,
			dir:   dir,
			dev:   true,
		}
		slog.Info("addons: a dev add-on is loaded", "id", id, "version", man.Version)
		m.mu.Lock()
		m.addons[id] = a
		m.mu.Unlock()
	}
}

// asksOf is everything a manifest declares, as what its card would have the owner agree to: for a
// dev add-on, putting its folder on the device is the agreement, so all of it is agreed.
func asksOf(man catalog.Manifest) catalog.Asks {
	a := catalog.Asks{
		Ports:        man.Ports,
		Root:         man.Root,
		Capabilities: man.Capabilities,
		Commands:     addonapi.CommandNames(man.Commands),
		Entities:     addonapi.EntityRefs(man.Entities),
		HARead:       man.HARead,
		HACall:       man.HACall,
		BLE:          man.BLE,
		Assistant:    man.Assistant.Names(),
	}
	if man.Assistant != nil {
		a.Sends = man.Assistant.Sends
	}
	if man.Talk != nil {
		a.TalkSends = man.Talk.Sends
	}
	return a
}
