// Package addons installs, runs, updates and removes add-ons: programs others make for TECHO5, which
// run on the device from userdata (docs/setup.md, Add-ons). It installs only what the signed catalog
// names (feature/addons/catalog), only from the setup page, where the warning is read and the box is
// ticked, and runs each add-on as a user of its own with only the ports it declared opened. The one
// thing it installs that the catalog does not name is an add-on of the owner's own, from an entry they
// give the setup page the address of, held to the catalog's checks and to more (own.go).
//
// It is the managed way to do what rc.local does by hand, which keeps working as it did: the card lists
// what it can see of hand-installed programs, and changes nothing about them.
//
// Home Assistant gets an update entity for each installed add-on, the way the firmware's shows, and
// can install an update from it only when the update asks for nothing the owner has not agreed to. It
// gets a switch for each as well, which is the setup page's Stop and Start.
package addons

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/internal/lib/peeruid"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/service"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

func init() {
	if !Here {
		return
	}
	// Last of all, after the daemon is up, as rc.local starts last at boot: an add-on that talks to the
	// device's own services (the Plex add-on drives its DLNA renderer) finds them there.
	component.Register(component.Network, Get(), component.Order(98),
		component.Supervise(service.Restart(10*time.Second, 5*time.Minute)))
}

// ScreenNote is a short note for the device's screen when an update asked for from Home Assistant
// cannot be installed from there.
type ScreenNote struct {
	Title, Message string
}

// Feature is the add-ons as a component of the device: the supervisor, and its Home Assistant
// entities.
type Feature struct {
	*Manager

	// Note fires when an update asked for from Home Assistant is refused or put back, so a device with a
	// screen can say so instead of the press looking like nothing happened.
	Note hook.Hook[ScreenNote]

	mu       sync.Mutex
	entities map[string]*esphome.Update // by add-on id
	// summarized is, by add-on id, the listing (Offer.Shown) the update entity's summary last told
	// Home Assistant about: an Install from Home Assistant that agrees to new Home Assistant reads is
	// to what that summary said, and is refused (ErrChanged) when the listing is not that any more.
	summarized map[string]string
	switches   map[string]*esphome.Switch // by add-on id
	// wanted is, by add-on id, what Home Assistant last asked of the switch, while that is carried out.
	wanted map[string]bool
}

var (
	once   sync.Once
	shared *Feature
)

// Get is the device's add-ons.
func Get() *Feature {
	once.Do(func() {
		f := &Feature{Manager: newManager(Root, realClock{}, runTool), entities: map[string]*esphome.Update{}, summarized: map[string]string{},
			switches: map[string]*esphome.Switch{}, wanted: map[string]bool{}}
		f.changed = f.publish
		// A loopback controller of the DLNA renderer stands for the owner when it is an installed
		// add-on's: the owner agreed to it, and its warning says add-ons can drive the device.
		peeruid.Trusted = f.InstalledUID
		shared = f
	})
	return shared
}

func (f *Feature) Name() string { return "addons" }

// Supported is whether add-ons run on this device: on a Dot only while it runs TECHO5's Linux,
// which has rc.local and the firewall this needs, rather than Fire OS (Run checks) — and on a Panel
// only as wasm modules, which is how the Panel runs them at all (wasmHost).
func Supported() bool { return Here && (!layout.OnAndroid() || wasmHost) }

// Run is the supervisor's, on a device that runs add-ons.
func (f *Feature) Run(ctx context.Context) error {
	if !Supported() {
		<-ctx.Done()
		return nil
	}
	return f.Manager.Run(ctx)
}

// Family is the catalog's name for this build's devices: "show", "spot" or "dot".
func Family() string { return family }

// ownMark is what follows the name of an add-on of the owner's own in Home Assistant.
const ownMark = " (your own)"

// objectID is an add-on's update entity: addon_<id>, the id's dashes as underscores.
func objectID(id string) string { return "addon_" + strings.ReplaceAll(id, "-", "_") }

// switchID is an add-on's switch: run_addon_<id>, which no entity of an add-on's own can be called, as
// those start with ObjectPrefix.
func switchID(id string) string { return "run_" + objectID(id) }

// objectIDsOf is every Home Assistant object id an add-on adds: its update entity's and its switch's, and
// under its prefix a button for each command and each entity it declares (feature/addonhost).
func objectIDsOf(id string, man catalog.Manifest) []string {
	out := []string{objectID(id), switchID(id)}
	for _, c := range man.Commands {
		out = append(out, ObjectPrefix(id)+c.Name)
	}
	for _, e := range man.Entities {
		out = append(out, ObjectPrefix(id)+e.ID)
	}
	return out
}

// listedOf is what Home Assistant is given of an add-on at the start of a connection: its update entity,
// its granted capabilities, its no-argument command buttons, its declared entities with all of their
// metadata, and what it is granted to read from Home Assistant (feature/hastate), so that an update
// changing any of them asks for the relist and reconnect that brings it.
func listedOf(rec record, man catalog.Manifest) []string {
	name := rec.Name
	if name == "" {
		name = rec.ID
	}
	out := []string{"update:" + objectID(rec.ID) + ":" + name}
	if man.API == 0 {
		return out
	}
	g := APIGrant{ID: rec.ID, Name: rec.Name, UID: rec.UID, Man: man, Agreed: rec.Agreed, Requires: rec.Requires, Place: rec.Place}
	caps := g.Capabilities()
	for _, c := range caps {
		out = append(out, "cap:"+c)
	}
	// A new page moves the entities and buttons, which Home Assistant learns with the list.
	if rec.Place != "" {
		out = append(out, "place:"+rec.ID+":"+rec.Place)
	}
	if slices.Contains(caps, addonapi.CapCommands) {
		for _, c := range man.Commands {
			if c.NeedsNothing() {
				out = append(out, "cmd:"+ObjectPrefix(rec.ID)+c.Name+":"+name)
			}
		}
	}
	if slices.Contains(caps, addonapi.CapEntities) {
		for _, e := range man.Entities {
			b, _ := json.Marshal(e)
			out = append(out, "entity:"+name+":"+string(b))
		}
	}
	if slices.Contains(caps, addonapi.CapHARead) {
		for _, r := range man.HARead {
			if slices.Contains(rec.Agreed.HARead, r) {
				out = append(out, "ha_read:"+r)
			}
		}
	}
	return out
}

// ObjectPrefix is what every Home Assistant object id an add-on adds starts with: its update entity's,
// and an underscore. Its entities and its commands' buttons (feature/addonhost) are named under it, so
// none can take the name of one of the device's own.
func ObjectPrefix(id string) string { return objectID(id) + "_" }

// Entities is an update entity and a switch for each installed add-on. Home Assistant reads the list once per
// connection, so an install or a removal asks for a reconnect (publish).
func (f *Feature) Entities() []esphome.Entity {
	if !Supported() {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	installed := f.Installed()
	keep := map[string]bool{}
	out := make([]esphome.Entity, 0, 2*len(installed))
	for _, s := range installed {
		keep[s.ID] = true
		name := "Add-on " + s.Name
		if s.Own {
			name += ownMark
		}
		e, ok := f.entities[s.ID]
		// Made again when its name is not the one it would have now: an add-on of the owner's own removed
		// and the catalog's of the same id installed, or the other way, is not the entity it was.
		if !ok || e.Base.Name != name {
			id := s.ID
			e = &esphome.Update{
				Base:      esphome.Base{ObjectID: objectID(id), Name: name, Icon: "mdi:puzzle"},
				OnCommand: func(cmd esphome.UpdateCommand) { f.command(id, cmd) },
			}
			f.entities[id] = e
			f.switches[id] = &esphome.Switch{
				Base:      esphome.Base{ObjectID: switchID(id), Name: name, Icon: "mdi:puzzle", Category: esphome.CategoryConfig},
				OnCommand: func(on bool) { f.switchTo(id, on) },
			}
		}
		e.Set(f.stateFor(s))
		sw := f.switches[s.ID]
		sw.Set(f.switchedOn(s))
		out = append(out, e, sw)
	}
	for id := range f.entities {
		if !keep[id] {
			delete(f.entities, id)
			delete(f.switches, id)
		}
	}
	for id := range f.summarized {
		if !keep[id] {
			delete(f.summarized, id)
		}
	}
	return out
}

// publish brings Home Assistant up to date: each entity's state, and when an add-on came or went, the
// entity list, which takes a reconnect.
func (f *Feature) publish(entitiesChanged bool) {
	if entitiesChanged {
		// The entity list is read again first: it is read once at start otherwise, and an add-on
		// installed since would have no update entity, nor any of its own, until a restart.
		component.Relist.Emit(struct{}{})
		component.Reconnect.Emit(struct{}{})
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.Installed() {
		if e, ok := f.entities[s.ID]; ok {
			e.Set(f.stateFor(s))
			f.switches[s.ID].Set(f.switchedOn(s))
		}
	}
}

// switchedOn is what an add-on's switch shows: whether it is meant to run, not whether it does, or what
// Home Assistant asked for while that is carried out. f.mu is held.
func (f *Feature) switchedOn(s Status) bool {
	if on, ok := f.wanted[s.ID]; ok {
		return on
	}
	return s.Enabled
}

// switchTo is Home Assistant turning an add-on's switch. A Stop takes as long as the add-on needs to shut
// down, so it is not waited for on Home Assistant's connection. One goroutine per add-on carries out what
// was asked last, so that an off and an on right after it end as on.
func (f *Feature) switchTo(id string, on bool) {
	f.mu.Lock()
	_, busy := f.wanted[id]
	f.wanted[id] = on
	f.mu.Unlock()
	f.publish(false)
	if busy {
		return
	}
	safe.Go("add-on switch from Home Assistant", func() {
		for done := false; !done; {
			f.mu.Lock()
			on := f.wanted[id]
			f.mu.Unlock()
			if err := f.enable(id, on); err != nil {
				slog.Warn("addons: a switch turned in Home Assistant did nothing", "id", id, "on", on, "err", err)
			}
			f.mu.Lock()
			if done = f.wanted[id] == on; done {
				delete(f.wanted, id)
			}
			f.mu.Unlock()
		}
		f.publish(false)
	})
}

// stateFor is entityState, remembering which listing it told Home Assistant about. f.mu is held. An
// update that asks for more is remembered only when the summary listed them: one that cannot be installed
// here, or that was rolled back, says that instead, and Install must not agree to a list never shown
// once the problem clears (it is refused, ErrChanged, until a summary with the list is published).
func (f *Feature) stateFor(s Status) esphome.UpdateState {
	listed := s.Update != nil && s.Update.Problem == "" && s.RolledBack != s.Update.Version
	if s.Update != nil && (len(s.Update.More) == 0 || s.Update.ByHA && listed) {
		f.summarized[s.ID] = s.Update.Shown
	} else {
		delete(f.summarized, s.ID)
	}
	return entityState(s)
}

// updateSummary is the release summary of an update that asks for something new, and whether Home
// Assistant's Install may agree to it: only when everything new is ordinary (Offer.Ordinary) and all of
// it, with the sentence that Install agrees, fits in what Home Assistant keeps, so the owner has seen
// all of what they agree to. offer calls it for that decision, so the text and the permission are one.
func updateSummary(o *Offer) (text string, byHA bool) {
	if o.Ordinary {
		text = "New in this version: " + strings.Join(summaryWords(o.More), "; ") + ". Install here agrees to it."
		if len([]rune(text)) <= maxSummary {
			return text, true
		}
	}
	if o.OnlyReads {
		return fmt.Sprintf("This update reads %d new Home Assistant entities. Install it from the device's setup page, where its warning and the list are shown.", len(o.More)), false
	}
	text = "New in this version: " + strings.Join(o.More, ", ") + ". It asks for more than the version installed: install it from the device's setup page, where its warning is shown."
	if len([]rune(text)) > maxSummary {
		text = fmt.Sprintf("This update asks for %d new things. Install it from the device's setup page, where its warning and the list are shown.", len(o.More))
	}
	return text, false
}

// maxSummary is the longest release summary Home Assistant keeps: it drops a longer one, which the
// card then shows as empty.
const maxSummary = 255

// clipSummary shortens a summary to what Home Assistant keeps, at a word.
func clipSummary(s string) string {
	r := []rune(s)
	if len(r) <= maxSummary {
		return s
	}
	cut := string(r[:maxSummary-1])
	if i := strings.LastIndex(cut, " "); i > maxSummary/2 {
		cut = cut[:i]
	}
	return cut + "…"
}

// entityState is what an add-on's update entity says: the version installed and the newest the catalog
// offers this device, and when that one cannot be installed from Home Assistant, why, in the title and
// in place of the release summary.
func entityState(s Status) esphome.UpdateState {
	st := esphome.UpdateState{CurrentVersion: s.Version, LatestVersion: s.Version, Title: s.Name,
		ReleaseURL: s.Repo}
	inProgress := s.Working != "" && s.Working != "removing"
	if s.Own {
		st.Title = s.Name + ownMark
	}
	switch {
	case s.Own:
		// Said in Home Assistant as on the setup page, and never installed from here (ErrOwnSetup).
		st.ReleaseSummary = "Your own add-on: it is not from TECHO5's add-on catalog and has not been looked over. " +
			"It is checked for updates and updated only from the device's setup page."
		if s.Update != nil {
			st.LatestVersion = s.Update.Version
			if !inProgress {
				st.Title = s.Name + ownMark + ": install from setup page"
			}
		}
	case s.Withdrawn != "":
		st.ReleaseSummary = "No longer listed in TECHO5's add-on catalog: " + s.Withdrawn +
			". Removing it from the device's setup page is suggested."
	case s.Update != nil:
		st.LatestVersion = s.Update.Version
		switch {
		case s.RolledBack == s.Update.Version:
			if !inProgress {
				st.Title = s.Name + ": update rolled back"
			}
			st.ReleaseSummary = s.RolledBack + " did not stay up on this device, so " + s.Version + " was put back."
		case s.Update.Problem != "":
			if !inProgress {
				st.Title = s.Name + ": cannot install here"
			}
			st.ReleaseSummary = "This update cannot be installed here: " + s.Update.Problem + "."
		case len(s.Update.More) > 0:
			text, byHA := updateSummary(s.Update)
			if !byHA && !inProgress {
				st.Title = s.Name + ": install from setup page"
			}
			st.ReleaseSummary = text
		}
	case s.RolledBack != "":
		st.ReleaseSummary = s.RolledBack + " did not stay up, so " + s.Version + " was put back."
	}
	st.ReleaseSummary = clipSummary(st.ReleaseSummary)
	// An update being installed shows as one, with its download's progress, whichever page asked for
	// it: the card in Home Assistant otherwise sits on Install for the minute of the download and the
	// minute of the trial.
	if inProgress {
		st.InProgress = true
		if s.Working == "downloading" {
			st.Progress = s.At * 100
		}
	}
	return st
}

// updateNote is the screen note for a failed update asked for from Home Assistant.
func updateNote(s Status, err error) (ScreenNote, bool) {
	if err == nil {
		return ScreenNote{}, false
	}
	switch {
	case errors.Is(err, ErrOwnSetup):
		return ScreenNote{
			Title:   s.Name,
			Message: s.Name + " is your own add-on: update it on the setup page.",
		}, true
	case errors.Is(err, ErrAsksMore) && s.Update != nil:
		return ScreenNote{
			Title:   s.Name,
			Message: s.Name + " " + s.Update.Version + " asks for more: approve it on the setup page.",
		}, true
	case errors.Is(err, ErrChanged) && s.Update != nil:
		return ScreenNote{
			Title:   s.Name,
			Message: s.Name + " " + s.Update.Version + " changed since Home Assistant showed it: look at it again.",
		}, true
	case errors.Is(err, ErrCannotInstall) && s.Update != nil && s.Update.Problem != "":
		return ScreenNote{
			Title:   s.Name,
			Message: s.Name + " " + s.Update.Version + " cannot be installed here: " + s.Update.Problem + ".",
		}, true
	case errors.Is(err, ErrRolledBack) && s.RolledBack != "":
		return ScreenNote{
			Title:   s.Name,
			Message: s.RolledBack + " did not stay up on this device, so " + s.Version + " was put back.",
		}, true
	}
	return ScreenNote{}, false
}

// command is Home Assistant asking to check or to install an add-on's update.
func (f *Feature) command(id string, cmd esphome.UpdateCommand) {
	switch cmd {
	case esphome.UpdateCheck:
		safe.Go("add-on catalog check", func() { _ = f.Refresh(context.Background()) })
	case esphome.UpdateInstall:
		safe.Go("add-on update from Home Assistant", func() {
			f.mu.Lock()
			shown := f.summarized[id]
			f.mu.Unlock()
			err := f.Update(context.Background(), id, shown, false, true)
			if err != nil {
				slog.Warn("addons: an update asked for from Home Assistant was not installed", "id", id, "err", err)
				for _, s := range f.Installed() {
					if s.ID == id {
						if n, ok := updateNote(s, err); ok {
							f.Note.Emit(n)
						}
						break
					}
				}
			}
			f.publish(false)
		})
	}
}
