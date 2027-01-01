package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/lib/safename"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Manifest is addon.json, which an add-on's release carries: what the device runs and what it opens.
// The catalog pins it by its hash, and a device checks it against the catalog's entry as well, so what
// is opened in the firewall is what was shown on the card.
type Manifest struct {
	ID      string `json:"id"`
	Version string `json:"version"`

	// Command is the program and any arguments that come first. The program is the release's binary,
	// installed under this name in the add-on's bin folder: a plain name, never a path.
	Command []string `json:"command"`

	// Args follow the command. {state} in one is the add-on's own folder for what it keeps, which
	// outlives updates.
	Args []string `json:"args,omitempty"`

	// Files are the names of the extra files its catalog entry pins beside the program (Version.Files),
	// installed read-only in the same bin folder under these names, where TECHO5_ADDON_BIN finds them.
	Files []string `json:"files,omitempty"`

	Ports []Port `json:"ports"`
	Root  bool   `json:"root"`

	// Page, when there is one, is the add-on's own page for the card to link to. {device} is the
	// device's address as the browser reached it.
	Page string `json:"page,omitempty"`

	MemoryMB int `json:"memory_mb"`
	// TmpMB, when positive, asks for a dedicated tmpfs of this many megabytes at
	// /run/techo5-addons/<id>/tmp (named in TECHO5_ADDON_TMP), emptied whenever the add-on stops.
	TmpMB int `json:"tmp_mb,omitempty"`

	// Drawer false ("page1") leaves the add-on's tile out of the drawer's Add-ons tab: an add-on whose
	// page is only ever brought up by a command or an event, as a picker in a voice flow is, and is
	// clutter the rest of the time. It still runs, answers its commands and entities, and its page
	// opens when it brings it up; the setup page lists it as any other. Only with the screen
	// capability, and its catalog entry says the same (Version.Drawer).
	Drawer *bool `json:"drawer,omitempty"`

	// Face ("face1") sets options for an add-on's page when chosen as the home screen: whether the
	// device draws a small time over the face, and whether the face draws the running timers itself
	// ("face2", with alarms.read) or shows Music Assistant's music itself ("face3"). Only with the screen.face capability.
	Face *addonapi.FaceOptions `json:"face,omitempty"`

	// StandsIn ("standin1") names the device's pages the add-on's page can stand in for, when the
	// owner chooses it: for now only "weather" (addonapi.StandInPages). Only with the screen.standin
	// capability, which needs it; its catalog entry says the same (Version.StandsIn).
	StandsIn []string `json:"stands_in,omitempty"`

	// Looks ("look1") declares that the add-on sends picture-layout canvas blocks on its home face
	// (screen.face) or full-screen page (screen.full). Only with screen.face or screen.full, and its
	// catalog entry says the same (Version.Looks), which infers "look1" in requires.
	Looks bool `json:"looks,omitempty"`

	// Place ("place1") is the page of the device in Home Assistant its entities and command buttons go
	// on (addonapi.Pages); without it they are on the device's own page. Only a catalog entry that says
	// the same (Version.Place) gives it.
	Place string `json:"place,omitempty"`

	// API is the add-on API level it speaks (pkg/addonapi), 0 for none: with one, the daemon makes it a
	// socket and names it in TECHO5_ADDON_API. Capabilities are what it uses of the API, each a line on
	// the consent screen; Commands, Settings and Entities declare what the capabilities of those names
	// serve. Its catalog entry repeats the capabilities, the commands' names and the entities, so the
	// card shows what the daemon will allow.
	API          int                `json:"api,omitempty"`
	Capabilities []string           `json:"capabilities,omitempty"`
	Commands     []addonapi.Command `json:"commands,omitempty"`
	Settings     *addonapi.Settings `json:"settings,omitempty"`
	Entities     []addonapi.Entity  `json:"entities,omitempty"`

	// HARead is what it reads from Home Assistant with ha.read: entity ids, or an entity's attribute as
	// entity:attribute. HACall is the actions it may ask Home Assistant to run with ha.call. Both are
	// listed in its catalog entry too, and named on the consent screen.
	HARead []string `json:"ha_read,omitempty"`
	HACall []string `json:"ha_call,omitempty"`

	// BLE is the advertised names of the Bluetooth LE devices it may hear of and connect to with
	// ble.connect (ble1); listed in its catalog entry too, and named on the consent screen.
	BLE []string `json:"ble,omitempty"`

	// Libraries are the folders it asks for with library.read (library1), each a use the owner gives a
	// folder of a network library for; listed in its catalog entry too, and named on the consent
	// screen.
	Libraries []addonapi.LibraryUse `json:"libraries,omitempty"`

	// Assistant is the commands the device's voice assistant may call (assistant1), each with what it
	// does for the model, and what they send out of the house; the same in its catalog entry, and on the
	// consent screen.
	Assistant *addonapi.Assistant `json:"assistant,omitempty"`

	// Talk is where the sound of a live voice turn goes (talk1); the same in its catalog entry, and on the
	// consent screen.
	Talk *addonapi.TalkTerms `json:"talk,omitempty"`
}

// maxManifest is a sanity bound on addon.json: a few hundred bytes for most, a few kilobytes for one
// that declares commands, settings and entities.
const maxManifest = 64 << 10

// MaxManifest is how much of a manifest is read.
func MaxManifest() int64 { return maxManifest }

// ParseManifest reads addon.json and checks it on its own terms.
func ParseManifest(b []byte) (Manifest, error) {
	var m Manifest
	if len(b) > maxManifest {
		return m, errors.New("addon.json: larger than any manifest should be")
	}
	if err := decodeStrict(b, &m); err != nil {
		return m, fmt.Errorf("addon.json: %w", err)
	}
	// "" and null read as no category here, but older firmware refuses the key whatever it holds,
	// and Matches would not ask for category1.
	var raw struct {
		Place    json.RawMessage              `json:"place"`
		Entities []map[string]json.RawMessage `json:"entities"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return m, fmt.Errorf("addon.json: %w", err)
	}
	if emptyValue(raw.Place) {
		return m, errors.New(`addon.json: "place" is empty; leave the key out`)
	}
	for i, e := range raw.Entities {
		if v, ok := e["category"]; ok && emptyValue(v) {
			return m, fmt.Errorf("addon.json: the entity %s has an empty category; leave the key out", m.Entities[i].Ref())
		}
	}
	return m, m.Valid()
}

// emptyValue is a key that is there and says nothing: "" or null.
func emptyValue(v json.RawMessage) bool { return string(v) == `""` || string(v) == "null" }

// Valid checks a manifest on its own terms.
func (m Manifest) Valid() error {
	switch {
	case !ValidID(m.ID):
		return fmt.Errorf("addon.json: %q is not an add-on id", m.ID)
	case m.Version == "":
		return errors.New("addon.json: no version")
	case len(m.Command) == 0:
		return errors.New("addon.json: no command")
	case !safename.OK(m.Command[0]) || strings.HasPrefix(m.Command[0], ".") || strings.ContainsAny(m.Command[0], " \t"):
		return fmt.Errorf("addon.json: the command %q is not a plain program name", m.Command[0])
	case m.MemoryMB <= 0:
		return errors.New("addon.json: no memory use")
	case m.TmpMB < 0 || m.TmpMB > MaxTmpMB:
		return fmt.Errorf("addon.json: tmp_mb %d is not between 0 and %d", m.TmpMB, MaxTmpMB)
	case m.TmpMB > 0 && m.Root:
		return errors.New("addon.json: an add-on running as root does not use tmp_mb")
	case Hidden(m.Drawer) && !slices.Contains(m.Capabilities, addonapi.CapScreen):
		return errors.New(`addon.json: "drawer": false is for an add-on with a page (the screen capability)`)
	case m.Face != nil && !slices.Contains(m.Capabilities, addonapi.CapScreenFace):
		return errors.New(`addon.json: "face" is for an add-on with the screen.face capability`)
	case m.Face != nil && m.Face.Timers && !slices.Contains(m.Capabilities, addonapi.CapAlarmsRead):
		return errors.New(`addon.json: "timers" in "face" is for an add-on with the alarms.read capability`)
	case m.Looks && !slices.Contains(m.Capabilities, addonapi.CapScreenFace) && !slices.Contains(m.Capabilities, addonapi.CapScreenFull):
		return fmt.Errorf(`addon.json: "looks" is for an add-on with %s or %s`, addonapi.CapScreenFace, addonapi.CapScreenFull)
	case m.Place != "" && !slices.Contains(addonapi.Pages, m.Place):
		return fmt.Errorf("addon.json: the place %q is not one of %s", m.Place, strings.Join(addonapi.Pages, ", "))
	case m.Place != "" && len(m.Entities) == 0 && len(m.Commands) == 0:
		return errors.New(`addon.json: "place" is for an add-on with entities or commands`)
	case len(m.StandsIn) > 0 && !slices.Contains(m.Capabilities, addonapi.CapScreenStandIn):
		return fmt.Errorf(`addon.json: "stands_in" is for an add-on with the %s capability`, addonapi.CapScreenStandIn)
	case slices.Contains(m.Capabilities, addonapi.CapScreenStandIn) && len(m.StandsIn) == 0:
		return fmt.Errorf(`addon.json: the %s capability needs "stands_in", the pages it stands in for`, addonapi.CapScreenStandIn)
	}
	if err := addonapi.ValidStandsIn(m.StandsIn); err != nil {
		return fmt.Errorf("addon.json: %w", err)
	}
	for _, a := range append(append([]string(nil), m.Command[1:]...), m.Args...) {
		if strings.ContainsRune(a, 0) {
			return errors.New("addon.json: an argument holds a NUL")
		}
	}
	if len(m.Files) > MaxFiles {
		return fmt.Errorf("addon.json: it names %d extra files, more than %d", len(m.Files), MaxFiles)
	}
	for i, f := range m.Files {
		switch {
		case !ValidFileName(f):
			return fmt.Errorf("addon.json: the extra file %q is not a plain file name", f)
		case f == m.Command[0]:
			// Both go into bin/: the file would take the program's place.
			return fmt.Errorf("addon.json: the extra file %q has the program's name", f)
		case NamesClash(f, m.Command[0]):
			// The program's download clears what matches its name and a dot, and the file's the
			// program's likewise (NamesClash).
			return fmt.Errorf("addon.json: the extra file %q and the program %q are one name and the other with a dot after it", f, m.Command[0])
		case slices.Contains(m.Files[:i], f):
			return fmt.Errorf("addon.json: the extra file %q is named twice", f)
		}
		for _, g := range m.Files[:i] {
			if NamesClash(f, g) {
				return fmt.Errorf("addon.json: the extra files %q and %q are one name and the other with a dot after it", g, f)
			}
		}
	}
	if err := m.validAPI(); err != nil {
		return err
	}
	if m.Page != "" {
		u, err := url.Parse(strings.ReplaceAll(m.Page, "{device}", "device.invalid"))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("addon.json: the page %q is not a web address", m.Page)
		}
	}
	return ValidPorts(m.Ports, m.Root)
}

// Matches checks a manifest against the catalog entry that pinned it, for a device of the architecture
// arch: the same add-on and version, asking for exactly what the entry says it asks for, and naming
// exactly the extra files the entry pins for that build. The hash already says it is the file that was
// looked over; this says the entry describes that file, so the card did not show one thing while the
// firewall opens another, or the add-on looks for a file the device was never given.
func (m Manifest) Matches(id string, v Version, arch string) error {
	switch {
	case m.ID != id:
		return fmt.Errorf("addon.json is %s's, not %s's", m.ID, id)
	case m.Version != v.Version:
		return fmt.Errorf("addon.json is for %s, not %s", m.Version, v.Version)
	case m.Root != v.Root:
		return errors.New("addon.json and the catalog differ on whether it runs as root")
	case m.TmpMB != v.TmpMB:
		return fmt.Errorf("addon.json asks for %d MB of scratch memory, and the catalog lists %d", m.TmpMB, v.TmpMB)
	case Hidden(m.Drawer) != Hidden(v.Drawer):
		return errors.New("addon.json and the catalog differ on whether its tile is in the drawer")
	case m.Looks != v.Looks:
		return errors.New("addon.json and the catalog differ on whether it uses picture layouts (looks)")
	case m.Place != v.Place:
		return fmt.Errorf("addon.json places the add-on on %q, and the catalog on %q", m.Place, v.Place)
	case !slices.Contains(v.Requires, addonapi.LevelCategory1) && slices.ContainsFunc(m.Entities, func(e addonapi.Entity) bool { return e.Category != "" }):
		return fmt.Errorf("addon.json gives entities a category, and the catalog does not require %s", addonapi.LevelCategory1)
	case !sameSet(m.StandsIn, v.StandsIn):
		return fmt.Errorf("addon.json stands in for other pages (%s) than the catalog lists (%s)",
			listOrNone(m.StandsIn), listOrNone(v.StandsIn))
	case !Same(m.Ports, v.Ports):
		return errors.New("addon.json asks for other ports than the catalog lists")
	case m.API != v.API:
		return fmt.Errorf("addon.json speaks API level %d, and the catalog lists %d", m.API, v.API)
	case !sameSet(m.Capabilities, v.Capabilities):
		return fmt.Errorf("addon.json uses other capabilities (%s) than the catalog lists (%s)",
			listOrNone(m.Capabilities), listOrNone(v.Capabilities))
	case !sameSet(addonapi.CommandNames(m.Commands), v.Commands):
		return fmt.Errorf("addon.json declares other commands (%s) than the catalog lists (%s)",
			listOrNone(addonapi.CommandNames(m.Commands)), listOrNone(v.Commands))
	case !sameSet(addonapi.EntityRefs(m.Entities), v.Entities):
		return fmt.Errorf("addon.json declares other entities (%s) than the catalog lists (%s)",
			listOrNone(addonapi.EntityRefs(m.Entities)), listOrNone(v.Entities))
	case !sameSet(m.HARead, v.HARead):
		return fmt.Errorf("addon.json reads other things from Home Assistant (%s) than the catalog lists (%s)",
			listOrNone(m.HARead), listOrNone(v.HARead))
	case !sameSet(m.HACall, v.HACall):
		return fmt.Errorf("addon.json calls other Home Assistant actions (%s) than the catalog lists (%s)",
			listOrNone(m.HACall), listOrNone(v.HACall))
	case !sameSet(m.BLE, v.BLE):
		return fmt.Errorf("addon.json names other Bluetooth devices (%s) than the catalog lists (%s)",
			listOrNone(m.BLE), listOrNone(v.BLE))
	case !slices.Equal(m.Libraries, v.Libraries):
		return errors.New("addon.json asks for other library folders than the catalog lists")
	case !reflect.DeepEqual(m.Assistant, v.Assistant):
		return errors.New("addon.json and the catalog differ on what it gives the assistant")
	case !reflect.DeepEqual(m.Talk, v.Talk):
		return errors.New("addon.json and the catalog differ on where the sound of a conversation goes (talk)")
	}
	names := slices.Sorted(slices.Values(m.Files))
	if pinned := FileNames(v.FilesFor(arch)); !slices.Equal(names, pinned) {
		return fmt.Errorf("addon.json names other extra files (%s) than the catalog pins for %s (%s)",
			listOrNone(names), arch, listOrNone(pinned))
	}
	return nil
}

func listOrNone(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// Expand is the manifest's arguments with {state} replaced by the add-on's folder for what it keeps.
func (m Manifest) Expand(state string) []string {
	out := make([]string, 0, len(m.Command)-1+len(m.Args))
	for _, a := range append(append([]string(nil), m.Command[1:]...), m.Args...) {
		out = append(out, strings.ReplaceAll(a, "{state}", state))
	}
	return out
}

// PageFor is the add-on's page as a link for a browser that reached the device at host, or "" when it
// has none.
func (m Manifest) PageFor(host string) string {
	if m.Page == "" {
		return ""
	}
	return strings.ReplaceAll(m.Page, "{device}", host)
}

// validAPI checks what the manifest declares for the add-on API: a level this build speaks, known
// capabilities named once, and the commands, settings and entities there exactly when the capability of
// that name is. A declaration without its capability would be drawn or offered while every request for
// it is refused; a capability without its declaration would be a consent line for nothing.
func (m Manifest) validAPI() error {
	declares := len(m.Capabilities) > 0 || len(m.Commands) > 0 || m.Settings != nil || len(m.Entities) > 0 ||
		len(m.HARead) > 0 || len(m.HACall) > 0 || len(m.BLE) > 0 || len(m.Libraries) > 0 || m.Assistant != nil || m.Talk != nil
	switch {
	case m.API == 0 && declares:
		return errors.New("addon.json: it declares capabilities, commands, settings or entities without \"api\"")
	case m.API == 0:
		return nil
	case m.API != addonapi.Version:
		return fmt.Errorf("addon.json: API level %d is not one this build speaks (%d)", m.API, addonapi.Version)
	case m.Root:
		// The API never answers root (pkg/addonapi/serve): a root shell could pose as the add-on.
		return errors.New("addon.json: an add-on that runs as root cannot use the API")
	}
	if err := ValidCapabilities(m.Capabilities); err != nil {
		return fmt.Errorf("addon.json: %w", err)
	}
	has := func(c string) bool { return slices.Contains(m.Capabilities, c) }
	switch {
	case has(addonapi.CapCommands) != (len(m.Commands) > 0):
		return errors.New("addon.json: commands are declared with the commands capability, and only with it")
	case has(addonapi.CapSettings) != (m.Settings != nil):
		return errors.New("addon.json: settings are declared with the settings capability, and only with it")
	case has(addonapi.CapEntities) != (len(m.Entities) > 0):
		return errors.New("addon.json: entities are declared with the entities capability, and only with it")
	case has(addonapi.CapHARead) != (len(m.HARead) > 0):
		return errors.New("addon.json: ha_read is listed with the ha.read capability, and only with it")
	case has(addonapi.CapHACall) != (len(m.HACall) > 0):
		return errors.New("addon.json: ha_call is listed with the ha.call capability, and only with it")
	case has(addonapi.CapBLEConnect) != (len(m.BLE) > 0):
		return errors.New("addon.json: ble is listed with the ble.connect capability, and only with it")
	case has(addonapi.CapLibraryRead) != (len(m.Libraries) > 0):
		return errors.New("addon.json: libraries are listed with the library.read capability, and only with it")
	case has(addonapi.CapAssistant) != (m.Assistant != nil):
		return errors.New("addon.json: assistant is declared with the assistant capability, and only with it")
	case has(addonapi.CapTalk) != (m.Talk != nil):
		return errors.New("addon.json: talk is declared with the talk capability, and only with it")
	}
	if err := m.Talk.Valid(); err != nil {
		return fmt.Errorf("addon.json: %w", err)
	}
	if err := m.Assistant.Valid(addonapi.CommandNames(m.Commands)); err != nil {
		return fmt.Errorf("addon.json: %w", err)
	}
	if err := m.Assistant.ValidAssistantTools(m.ID); err != nil {
		return fmt.Errorf("addon.json: %w", err)
	}
	if err := addonapi.ValidLibraryUses(m.Libraries); err != nil {
		return fmt.Errorf("addon.json: %w", err)
	}
	if err := addonapi.ValidHARead(m.HARead); err != nil {
		return fmt.Errorf("addon.json: %w", err)
	}
	if err := addonapi.ValidHACall(m.HACall); err != nil {
		return fmt.Errorf("addon.json: %w", err)
	}
	if err := addonapi.ValidBLENames(m.BLE); err != nil {
		return fmt.Errorf("addon.json: %w", err)
	}
	if err := addonapi.ValidCommands(m.Commands); err != nil {
		return fmt.Errorf("addon.json: %w", err)
	}
	if m.Settings != nil {
		if err := m.Settings.Valid(); err != nil {
			return fmt.Errorf("addon.json: %w", err)
		}
	}
	if err := addonapi.ValidEntities(m.Entities); err != nil {
		return fmt.Errorf("addon.json: %w", err)
	}
	if has(addonapi.CapScreenHold) && len(m.Commands) == 0 && !slices.ContainsFunc(m.Entities, func(e addonapi.Entity) bool {
		return e.Domain == addonapi.DomainSwitch
	}) {
		return fmt.Errorf("addon.json: %s needs a command or a switch entity, so Home Assistant can turn it on and off", addonapi.CapScreenHold)
	}
	// A command's button and an entity share the add-on's object ids in Home Assistant
	// (addon_<id>_<name>), so a name may be one or the other.
	for _, c := range m.Commands {
		if _, ok := addonapi.FindEntity(m.Entities, c.Name); ok {
			return fmt.Errorf("addon.json: %s is both a command and an entity", c.Name)
		}
	}
	return nil
}

// ValidCapabilities checks a list of capabilities: each one this build knows, named once, and at least
// one, as an API with none is of no use and shows nothing on the consent screen.
func ValidCapabilities(caps []string) error {
	if len(caps) == 0 {
		return errors.New("it speaks the API but uses no capability of it")
	}
	for i, c := range caps {
		switch {
		case !slices.Contains(addonapi.Capabilities, c):
			return fmt.Errorf("%q is not a capability this build knows (%s)", c, strings.Join(addonapi.Capabilities, ", "))
		case slices.Contains(caps[:i], c):
			return fmt.Errorf("the capability %s is named twice", c)
		}
	}
	// The words said are given with the voice events, never on their own.
	if slices.Contains(caps, addonapi.CapVoiceTranscripts) && !slices.Contains(caps, addonapi.CapVoiceEvents) {
		return fmt.Errorf("the capability %s needs %s", addonapi.CapVoiceTranscripts, addonapi.CapVoiceEvents)
	}
	// What the assistant may call is some of the add-on's commands.
	if slices.Contains(caps, addonapi.CapAssistant) && !slices.Contains(caps, addonapi.CapCommands) {
		return fmt.Errorf("the capability %s needs %s", addonapi.CapAssistant, addonapi.CapCommands)
	}
	// Listening on follows an answer to the assistant.
	if slices.Contains(caps, addonapi.CapListenLonger) && !slices.Contains(caps, addonapi.CapAssistant) {
		return fmt.Errorf("the capability %s needs %s", addonapi.CapListenLonger, addonapi.CapAssistant)
	}
	// Sounds the owner uploads are played with sound.play, so they come with the sound capability.
	if slices.Contains(caps, addonapi.CapSoundUpload) && !slices.Contains(caps, addonapi.CapSound) {
		return fmt.Errorf("the capability %s needs %s", addonapi.CapSoundUpload, addonapi.CapSound)
	}
	// An answer is part of a turn, so whoever is told of it is told of turns.
	if slices.Contains(caps, addonapi.CapAnswerEntities) && !slices.Contains(caps, addonapi.CapVoiceEvents) {
		return fmt.Errorf("the capability %s needs %s", addonapi.CapAnswerEntities, addonapi.CapVoiceEvents)
	}
	// What is done with an answer's entities is done from the add-on's page, with those it was told of.
	if slices.Contains(caps, addonapi.CapAnswerControl) && (!slices.Contains(caps, addonapi.CapAnswerEntities) || !slices.Contains(caps, addonapi.CapScreen)) {
		return fmt.Errorf("the capability %s needs %s and %s", addonapi.CapAnswerControl, addonapi.CapAnswerEntities, addonapi.CapScreen)
	}
	// Add-on wake word detection runs over the mic1 audio stream, so wake.detect requires mic.listen
	// and never stands on its own.
	if slices.Contains(caps, addonapi.CapWakeDetect) && !slices.Contains(caps, addonapi.CapMicListen) {
		return fmt.Errorf("the capability %s needs %s", addonapi.CapWakeDetect, addonapi.CapMicListen)
	}
	// Holding the screen holds the add-on's page, in answer to Home Assistant.
	if slices.Contains(caps, addonapi.CapScreenHold) {
		if !slices.Contains(caps, addonapi.CapScreen) {
			return fmt.Errorf("the capability %s needs %s", addonapi.CapScreenHold, addonapi.CapScreen)
		}
		if !slices.Contains(caps, addonapi.CapCommands) && !slices.Contains(caps, addonapi.CapEntities) {
			return fmt.Errorf("the capability %s needs %s or %s", addonapi.CapScreenHold, addonapi.CapCommands, addonapi.CapEntities)
		}
	}
	if slices.Contains(caps, addonapi.CapPanel) && !slices.Contains(caps, addonapi.CapScreen) {
		return fmt.Errorf("the capability %s needs %s", addonapi.CapPanel, addonapi.CapScreen)
	}
	// Hardware video stream offload runs by suspending an add-on's DRM panel lease via its seat socket.
	if slices.Contains(caps, addonapi.CapVideoStream) && !slices.Contains(caps, addonapi.CapPanel) {
		return fmt.Errorf("the capability %s needs %s", addonapi.CapVideoStream, addonapi.CapPanel)
	}
	// Both own audio.sock: the panel's while it holds the screen, audio.play's for as long as the add-on runs.
	if slices.Contains(caps, addonapi.CapPanel) && slices.Contains(caps, addonapi.CapAudioPlay) {
		return fmt.Errorf("the capability %s cannot go with %s, which plays audio already", addonapi.CapAudioPlay, addonapi.CapPanel)
	}
	if slices.Contains(caps, addonapi.CapNowPlaying) && !slices.Contains(caps, addonapi.CapAudioPlay) {
		return fmt.Errorf("the capability %s needs %s", addonapi.CapNowPlaying, addonapi.CapAudioPlay)
	}
	if slices.Contains(caps, addonapi.CapScreenFull) && !slices.Contains(caps, addonapi.CapScreen) {
		return fmt.Errorf("the capability %s needs %s", addonapi.CapScreenFull, addonapi.CapScreen)
	}
	// A whole-screen page has no name bar, so its × and the swipe down are its only way out; a hold takes
	// both away, which would leave a page that names nobody and cannot be left.
	if slices.Contains(caps, addonapi.CapScreenFull) && slices.Contains(caps, addonapi.CapScreenHold) {
		return fmt.Errorf("the capability %s cannot go with %s", addonapi.CapScreenFull, addonapi.CapScreenHold)
	}
	// A home face is the add-on's page in the clock's place, so it needs screen, and it is the opposite
	// of a held screen or taking over the panel: everything that outranks the clock outranks a face.
	if slices.Contains(caps, addonapi.CapScreenFace) {
		if !slices.Contains(caps, addonapi.CapScreen) {
			return fmt.Errorf("the capability %s needs %s", addonapi.CapScreenFace, addonapi.CapScreen)
		}
		if slices.Contains(caps, addonapi.CapScreenHold) {
			return fmt.Errorf("the capability %s cannot go with %s", addonapi.CapScreenFace, addonapi.CapScreenHold)
		}
		if slices.Contains(caps, addonapi.CapPanel) {
			return fmt.Errorf("the capability %s cannot go with %s", addonapi.CapScreenFace, addonapi.CapPanel)
		}
	}
	// A stand-in page is the add-on's page brought up where the device would put up its own, so it
	// needs a page (screen).
	if slices.Contains(caps, addonapi.CapScreenStandIn) && !slices.Contains(caps, addonapi.CapScreen) {
		return fmt.Errorf("the capability %s needs %s", addonapi.CapScreenStandIn, addonapi.CapScreen)
	}
	return nil
}

// Hidden is whether a drawer setting (Manifest.Drawer, Version.Drawer) leaves the tile out: only an
// explicit false does.
func Hidden(drawer *bool) bool { return drawer != nil && !*drawer }

// sameSet is whether two lists hold the same names, in any order.
func sameSet(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}
