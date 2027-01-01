// Package catalog is the add-on catalog's format: the list of add-ons TECHO5 has looked over, which a
// device installs from and nothing else (feature/addons). It is catalog.json in its own repository,
// github.com/HuskerMinion/techo5-addons, and a device believes it only with the release key's
// signature (update.FetchSignedCatalogV2, update.FetchSignedCatalog).
//
// The source is format 2, and cmd/mkcatalog publishes it twice: whole, as catalog-v2.json, and as
// catalog.json, in format 1, with only the versions a format 1 device can read. A format 1 device reads
// its catalog strictly and refuses all of it for one field it does not know, so a version that uses
// anything format 1 has no word for (extra files, today) is left out of its copy rather than breaking
// it. Format 2 is how that never has to happen again: a version names in "requires" the features it
// needs, and a device skips a version that needs one it does not know, instead of refusing the catalog.
// A field is still refused where nothing names it: a version that uses a feature has to require it,
// and a device that knows the feature reads its fields as strictly as the rest.
//
// The format lives here, apart from the feature that runs add-ons, so that the command that checks and
// signs the file and the device that reads it parse it with the same definition: a catalog written by
// hand that the device would refuse is refused before it is signed, rather than found out on devices.
//
// What an entry pins is what was looked over: each version's binaries by their SHA-256, any extra files
// it brings beside them by theirs, the manifest the version ships (addon.json) by its own, and what it
// asks of the device, its ports and whether it runs as root. A device opens in its firewall only what the catalog says, so a manifest that asks for
// more than its entry is refused even when its hash would match.
package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/mdi"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safename"
	"github.com/HuskerMinion/techo5/echod/internal/update"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Format is the newest catalog format this build reads, and FormatV1 the first, which devices before
// format 2 read and nothing else. A catalog of a newer format is refused rather than half read: a field
// this build does not know could be one that limits what an add-on may do. Format 2 grows by Features
// rather than by new formats; a new format is for a change a version's requires cannot carry, and goes
// out under a file name of its own beside these.
const (
	FormatV1 = 1
	Format   = 2
)

// Features are what a format 2 version can require that this build knows: "files", the extra files a
// version brings (Version.Files), "api1", the add-on API's first level (Version.API, pkg/addonapi),
// "screen1", its screen (the screen capability), "voice1", stage 3: its voice (the voice.events and
// voice.transcripts capabilities) and Home Assistant reads and calls (ha.read and ha.call), and
// "hold1", holding the screen (screen.hold), "turn1", a look for the turn screen (turn.style),
// "turn2", turn2 pack fields beside turn.style (heading, words, font, pack fps), "skin1", a skin for
// the whole screen (screen.skin), "face1", an add-on's page as the home screen (screen.face), "face2", one that draws the running timers itself, "standin1", an add-on's page in place of one
// of the device's own (screen.standin, stands_in),
// "device1", stage 4: the buttons, the device's state and its alarms (buttons, device.state,
// alarms.read), which a version with voice.events may also require for the turn and near_miss events,
// "page1", the page's options: the whole screen (screen.full) and no tile in the drawer ("drawer":
// false), "card1", the card's forms (a line card, "form": "line"), which a version with the screen
// may require, "sound1", add-on tone filters (sound.tone, #927), on every device, "radio1", the
// device's built-in radio (radio.control), on the Shows and the Spot, and "look1", picture layouts
// (canvas root blocks on screen.face or screen.full pages, "looks": true), "mic1", room audio
// (mic.listen, docs/mic1-plan.md), on every device, "wake1", add-on wake words (wake.detect,
// docs/addon-wake-plan.md), on every device, "boards2", naming a board added to Boards
// after the first list (newerBoards: the ThinkSmart View, the Dot 4 and the Dot 5), which an older
// device would refuse the whole catalog for, "boards3", likewise for the boards added after those
// (newerBoards3: the Echo 4th gen), which a device that knows boards2 would still refuse, "boards4", likewise
// again (newerBoards4: the 2019 Echo Dot 3rd gen), "boards5", likewise again (newerBoards5: the Echo Plus
// 2nd gen), "boards6", likewise again (newerBoards6: the Echo Dot 3rd gen with clock), and "audio1", an add-on's own audio (audio.play), on
// every device, and "category1", an entity's category (Entity.Category), which an older device would
// refuse the manifest for, "text1", a text entity, a domain an older device does not know, and
// "place1", the page of the device the entities are on (Version.Place), "upload1", sounds the owner
// uploads for the add-on on its card (sound.upload), on every device, "calendar1", reading the
// calendars this device shows (calendar.read), on every device, and "nowplaying1", what an add-on's
// own audio plays shown with its buttons (nowplaying), "assistant1", commands the device's voice
// assistant may call (assistant), and "answer1", the entities an answer is about (answer.entities,
// answer.control), on every device, and "camera1", showing the cameras the owner ticks for it
// (camera.view), on the Shows and the Spot, and "listen1", listening on after an answer it gives the
// voice assistant (listen.longer), on every device, and "talk1", answering a wake word with live voice
// (talk), on every device with microphones, and "ble1", the Bluetooth LE devices the owner agrees to by name
// (ble.connect), on every device with Bluetooth. A version that
// requires anything else is for a newer TECHO5, and is skipped. Each feature here is a field a version may use only when it requires the
// feature: a device before stage 2 does not know the screen capability, and would refuse the catalog.
var Features = []string{"files", addonapi.LevelAPI1, addonapi.LevelScreen1, addonapi.LevelVoice1, addonapi.LevelHold1, addonapi.LevelPanel1, addonapi.LevelVideoStream1, addonapi.LevelTmp1, addonapi.LevelTurn1, addonapi.LevelTurn2, addonapi.LevelSkin1, addonapi.LevelFace1, addonapi.LevelFace2, addonapi.LevelStandin1, addonapi.LevelLibrary1, addonapi.LevelDevice1, addonapi.LevelPage1, addonapi.LevelCard1, addonapi.LevelSound1, addonapi.LevelVolume1, addonapi.LevelClaim1, addonapi.LevelWeather1, addonapi.LevelCalendar1, addonapi.LevelUpload1, addonapi.LevelRadio1, addonapi.LevelLook1, addonapi.LevelLook2, addonapi.LevelMic1, addonapi.LevelWake1, addonapi.LevelAudio1, addonapi.LevelCategory1, addonapi.LevelText1, addonapi.LevelPlace1, featureBoards2, featureBoards3, featureBoards4, featureBoards5, featureBoards6, addonapi.LevelNowPlaying1, addonapi.LevelAssistant1, addonapi.LevelAnswer1, addonapi.LevelCamera1, addonapi.LevelListen1, addonapi.LevelTalk1, addonapi.LevelBLE1}

// Catalog is the whole file.
type Catalog struct {
	Format int `json:"format"`

	// Serial goes up with every catalog signed. A device keeps the highest it has believed and refuses
	// a lower one: an old catalog is signed as well as today's, and served again it would bring back a
	// listing since withdrawn.
	Serial int64 `json:"serial"`

	// Expires is when the catalog stops being believed for new installs and updates: cmd/mkcatalog sets
	// it a month after signing. A device kept from every newer catalog (by a network that serves it an
	// old one, or none) would otherwise go on offering a version withdrawn since for as long as it ran.
	// Its installed add-ons keep running; only the offers stop, and the card says why. The repository's
	// copy has none: it is stamped into the copy that is signed.
	Expires time.Time `json:"expires,omitzero"`

	Addons []Addon `json:"addons"`
}

// Expired is whether the catalog may no longer be installed from at now: past its expiry, or never
// stamped with one.
func (c Catalog) Expired(now time.Time) bool { return c.Expires.IsZero() || !now.Before(c.Expires) }

// Addon is one add-on and every version of it that was looked over.
type Addon struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Author  string `json:"author"`
	Summary string `json:"summary"`
	Repo    string `json:"repo"`
	Page    string `json:"page"`

	// Withdrawn, when not empty, is why the add-on is no longer listed. The entry stays so a device
	// that has it can say so and suggest removing it; nothing of it is installed from then on.
	Withdrawn string `json:"withdrawn,omitempty"`

	Versions []Version `json:"versions"`

	// Skipped are the versions this build left out as needing a feature it does not know (Parse), by
	// version: an add-on with nothing else is shown as needing a newer TECHO5, not hidden.
	Skipped []string `json:"-"`
}

// NeedsNewer is whether every version of the add-on needs a newer TECHO5 than this build to read.
func (a Addon) NeedsNewer() bool { return len(a.Versions) == 0 && len(a.Skipped) > 0 }

// Version is one release of an add-on, as it was looked over. A new release is a new entry: a version
// is never trusted because an earlier one was.
type Version struct {
	Version string `json:"version"`

	// Requires names the features the version needs (Features), in format 2: a device that does not
	// know one skips the version, rather than refusing the catalog over a field it cannot read. A
	// version that uses a feature names it, so a device that knows it reads it strictly. Format 1 has
	// none, and its copy of the catalog leaves out every version that requires anything (V1).
	Requires []string `json:"requires,omitempty"`

	// MinTECHO5 is the oldest TECHO5 each family runs it on, by family ("show", "spot", "dot"). A
	// family it does not name is one it does not run on.
	MinTECHO5 map[string]string `json:"min_techo5"`

	// Boards narrows the families to these boards (layout.Board: "cronos", "athena", "rook", "biscuit"
	// and the rest). Empty is every board of the families named.
	Boards []string `json:"boards,omitempty"`

	// Binaries are the program for each architecture ("arm", "arm64"): a release asset, its SHA-256
	// and its size.
	Binaries map[string]update.Binary `json:"binaries"`

	// Files are the extra files each build brings beside its program, by the same architecture as
	// Binaries: the one of the TECHO5 build that gets them, whatever is inside them. A program built
	// for arm that unpacks another project's arm64 release lists that release under "arm". Each is
	// pinned as a binary is and installed read-only in the add-on's bin folder under its name, which
	// its addon.json names too. Every build lists the same names, as one addon.json serves them all.
	Files map[string][]File `json:"files,omitempty"`

	// Manifest is the addon.json this version ships, pinned by its hash. A version without one is
	// listed but cannot be installed: what it would run and open is not pinned.
	Manifest *update.Binary `json:"manifest,omitempty"`

	// What it asks of the device, shown before it is installed and checked against its manifest.
	Ports    []Port `json:"ports"`
	Root     bool   `json:"root"`
	MemoryMB int    `json:"memory_mb"`
	TmpMB    int    `json:"tmp_mb,omitempty"`
	DiskMB   int    `json:"disk_mb"`

	// Drawer false leaves the add-on's tile out of the drawer's Add-ons tab, as its addon.json says
	// (requires "page1"; Manifest.Drawer). A reviewer lets it through only for a page that is brought
	// up by a command or an event, never one meant to be opened by hand.
	Drawer *bool `json:"drawer,omitempty"`

	// Looks true ("look1") says the add-on sends canvas root blocks on its home face (screen.face)
	// or full-screen page (screen.full), as its addon.json says (Manifest.Looks). Having it on the
	// version lets Version.uses infer "look1" directly so older firmware skips the version rather
	// than refusing its canvas scenes at runtime.
	Looks bool `json:"looks,omitempty"`

	// Place ("place1") is the page of the device in Home Assistant the add-on's entities go on
	// (addonapi.Pages), as its addon.json says (Manifest.Place). The signed catalog gives it, so which
	// add-ons are on a page of the device's own is decided where they are listed.
	Place string `json:"place,omitempty"`

	// StandsIn names the device's pages the add-on can stand in for, as its addon.json says
	// (Manifest.StandsIn; requires "standin1"): for now only "weather", the forecast page. The
	// consent screen says so, and the owner still chooses it on the page's select.
	StandsIn []string `json:"stands_in,omitempty"`

	// API is the add-on API level the version speaks, as its addon.json says (requires "api1"), and
	// Capabilities what it uses of it, each a line on the consent screen. Commands are the names of the
	// commands it declares and Entities its entities as domain.id ("sensor.step"), which the consent
	// screen lists and which ask again when an update adds one.
	API          int      `json:"api,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	Commands     []string `json:"commands,omitempty"`
	Entities     []string `json:"entities,omitempty"`

	// HARead and HACall are what it reads from Home Assistant and the actions it may call there, as its
	// addon.json lists them (requires "voice1"), each named on the consent screen.
	HARead []string `json:"ha_read,omitempty"`
	HACall []string `json:"ha_call,omitempty"`

	// BLE is the advertised names of the Bluetooth LE devices it may connect to, as its addon.json lists
	// them (requires "ble1"), each named on the consent screen.
	BLE []string `json:"ble,omitempty"`

	// Libraries are the library folders it asks for, as its addon.json lists them (requires
	// "library1"), each named with what it is for on the consent screen.
	Libraries []addonapi.LibraryUse `json:"libraries,omitempty"`

	// Assistant is the commands the device's voice assistant may call and what they send out, as its
	// addon.json says (requires "assistant1"), named on the consent screen. A reviewer checks what it
	// says of what is sent out against what the add-on does.
	Assistant *addonapi.Assistant `json:"assistant,omitempty"`

	// Talk is where the sound of a live voice turn goes, as its addon.json says (requires "talk1"), named
	// and reviewed alike.
	Talk *addonapi.TalkTerms `json:"talk,omitempty"`

	// Icon is the add-on's mark on the device's screen (its tile under the Add-ons tab, its item on the
	// Spot's dial, its page's name bar and its card's label), a Material Design Icons name as Home
	// Assistant gives one ("mdi:chef-hat"), chosen by whoever reviews the listing, never by the add-on:
	// neither its manifest nor anything it sends can set or change it, as an icon it picked could pass
	// for one of the device's own. Without one the mark is the add-on's initials. It marks a page, so
	// only a version with the screen capability has one, and it is a field of the version, not of the
	// add-on, so that it rides on "screen1": a device that does not know the screen skips the version
	// whole, where an unknown key beside the add-on's name would have every device before it refuse
	// the catalog (decodeStrict).
	Icon string `json:"icon,omitempty"`

	// Withdrawn, when not empty, is why this version is no longer listed (a later one may be).
	Withdrawn string `json:"withdrawn,omitempty"`

	// Todo is a note for whoever signs the catalog next, never shown on a device.
	Todo string `json:"todo,omitempty"`
}

// File is one extra file a version pins: the name it is installed under, beside the program, and the
// download it is, checked as the binary is.
type File struct {
	Name string `json:"name"`
	update.Binary
}

// Extra files are held to a few, and to a size the device's storage can take beside everything else:
// they are for what a program needs beside it (another project's release it unpacks, a model), not
// for bringing a second add-on along.
const (
	MaxFiles   = 8
	MaxFilesMB = 128
	MaxTmpMB   = 256
)

// fileNamePattern is an extra file's name: a plain file name of letters, digits, dots, dashes,
// underscores and pluses, not starting with a dot. It is joined to the add-on's bin folder, and shown
// on the card and in the logs, so nothing that walks a path, hides, or reads as something else.
var fileNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)

// ValidFileName reports whether name can be an extra file's name. None ends in ".part": a download
// into bin/ is written as <name>.<hash>.part and, before it starts, clears what an earlier try left
// matching <name>.*.part (update.download), which would take a finished file of such a name with it.
func ValidFileName(name string) bool {
	return fileNamePattern.MatchString(name) && safename.OK(name) && !strings.HasSuffix(name, ".part")
}

// NamesClash is whether two names in one bin/ folder would tread on each other's downloads: the same
// name, or one that is the other followed by a dot. Downloading a, update.download clears a.*.part,
// which is where a.b's download is written.
func NamesClash(a, b string) bool {
	return a == b || strings.HasPrefix(b, a+".") || strings.HasPrefix(a, b+".")
}

// FilesFor is the extra files the build for arch brings.
func (v Version) FilesFor(arch string) []File { return v.Files[arch] }

// FileNames is the names of files, sorted.
func FileNames(files []File) []string {
	names := make([]string, 0, len(files))
	for _, f := range files {
		names = append(names, f.Name)
	}
	slices.Sort(names)
	return names
}

// FilesMB is how much room files take, in whole megabytes, rounded up.
func FilesMB(files []File) int64 {
	var n int64
	for _, f := range files {
		n += f.Size
	}
	return (n + 1<<20 - 1) >> 20
}

// validFiles checks a version's extra files: for an architecture it has a binary for, each a plain
// name given once, pinned, a few of them and not too large; and the same names for every build.
func (v Version) validFiles(what string, link linkRule) error {
	var first []string
	firstArch := ""
	for _, arch := range Arches {
		files, listed := v.Files[arch]
		_, built := v.Binaries[arch]
		switch {
		case listed && !built:
			return fmt.Errorf("catalog: %s has extra files for %s, which it has no binary for", what, arch)
		case listed && len(files) == 0:
			return fmt.Errorf("catalog: %s lists no extra files for %s; leave %s out instead", what, arch, arch)
		case len(files) > MaxFiles:
			return fmt.Errorf("catalog: %s has %d extra files for %s, more than %d", what, len(files), arch, MaxFiles)
		}
		var total int64
		seen := map[string]bool{}
		for _, f := range files {
			if !ValidFileName(f.Name) {
				return fmt.Errorf("catalog: %s's extra file %q for %s is not a plain file name (letters, digits, dots, dashes, underscores and pluses, not starting with a dot)", what, f.Name, arch)
			}
			if seen[f.Name] {
				return fmt.Errorf("catalog: %s lists the extra file %s twice for %s", what, f.Name, arch)
			}
			for other := range seen {
				if NamesClash(other, f.Name) {
					return fmt.Errorf("catalog: %s's extra files %s and %s for %s are one name and the other with a dot after it, whose downloads would tread on each other", what, other, f.Name, arch)
				}
			}
			seen[f.Name] = true
			if err := pinned(f.Binary, link); err != nil {
				return fmt.Errorf("catalog: %s's extra file %s for %s: %w", what, f.Name, arch, err)
			}
			// Each one is held to the cap on its own before it is added: a few sizes near 2^63 would
			// otherwise wrap the total negative and pass the check below, and the room asked of the
			// device with it.
			if f.Size > MaxFilesMB<<20 {
				return fmt.Errorf("catalog: %s's extra file %s for %s is larger than %d MB", what, f.Name, arch, MaxFilesMB)
			}
			total += f.Size
		}
		if total > MaxFilesMB<<20 {
			return fmt.Errorf("catalog: %s's extra files for %s come to more than %d MB", what, arch, MaxFilesMB)
		}
		// One addon.json names the files for every build (Manifest.Matches), so every build brings the
		// same names; a build with none where another has some could never match it.
		if !built || len(v.Files) == 0 {
			continue
		}
		names := FileNames(files)
		if firstArch == "" {
			first, firstArch = names, arch
		} else if !slices.Equal(first, names) {
			return fmt.Errorf("catalog: %s's builds for %s and %s bring different extra files; one addon.json names them for both", what, firstArch, arch)
		}
	}
	for arch := range v.Files {
		if !slices.Contains(Arches, arch) {
			return fmt.Errorf("catalog: %s has extra files for %q, which is not an architecture (%s)", what, arch, strings.Join(Arches, ", "))
		}
	}
	return nil
}

// Port is one port, or one range of them, an add-on needs open on Wi-Fi.
type Port struct {
	Proto string `json:"proto"` // tcp or udp
	Port  int    `json:"port,omitempty"`
	From  int    `json:"from,omitempty"`
	To    int    `json:"to,omitempty"`
	Why   string `json:"why"`
}

// Families are the device families a version can name, one per build (feature/addons family_*.go).
// The Panel is not among them: Android does not let an app run a program it downloaded.
var Families = []string{"show", "spot", "dot"}

// Boards are the boards a version can name, by family.
var Boards = map[string][]string{
	"show": {"cronos", "checkers", "crown", "athena", "skylight", "thinksmart"},
	"spot": {"rook"},
	"dot":  {"biscuit", "radar", "donut", "cupcake", "brownie", "cannoli", "churro", "laser", "crumpet", "lidar", "doebrite"},
}

// newerBoards joined Boards after devices shipped with the first list. A device from before them
// refuses a catalog that has a version naming one, so such a version requires featureBoards2 and an
// older device skips just that version.
var newerBoards = []string{"thinksmart", "brownie", "cannoli", "churro"}

// featureBoards2 is the feature a version requires when it names one of newerBoards.
const featureBoards2 = "boards2"

// newerBoards3 joined Boards after devices shipped knowing boards2 and newerBoards: such a device would
// refuse a catalog with a version naming one, so that version requires featureBoards3 and the device
// skips it.
var newerBoards3 = []string{"laser"}

// featureBoards3 is the feature a version requires when it names one of newerBoards3.
const featureBoards3 = "boards3"

// newerBoards4 joined Boards after devices shipped knowing boards3 and newerBoards3, so a version naming
// one requires featureBoards4, for the same reason.
var newerBoards4 = []string{"crumpet"}

// featureBoards4 is the feature a version requires when it names one of newerBoards4.
const featureBoards4 = "boards4"

// newerBoards5 joined Boards after devices shipped knowing boards4 and newerBoards4, so a version naming
// one requires featureBoards5, for the same reason.
var newerBoards5 = []string{"lidar"}

// featureBoards5 is the feature a version requires when it names one of newerBoards5.
const featureBoards5 = "boards5"

// newerBoards6 joined Boards after devices shipped knowing boards5 and newerBoards5, so a version naming
// one requires featureBoards6, for the same reason.
var newerBoards6 = []string{"doebrite"}

// featureBoards6 is the feature a version requires when it names one of newerBoards6.
const featureBoards6 = "boards6"

// Arches are the architectures a binary can be for.
var Arches = []string{"arm", "arm64"}

// idPattern is an add-on id: lowercase letters, digits and dashes, starting with a letter. It names a
// folder and a firewall rule's owner, and goes into a Home Assistant object id, so nothing else.
var idPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,39}$`)

// ValidID reports whether id can be an add-on's id.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// Reserved are the ports TECHO5 serves itself (tools/linux/rootfs/usr/local/sbin/techo5-firewall, and
// the Dot's): an add-on may not ask for one. It could not listen there beside the daemon anyway, and a
// listing that seemed to open one would say something about the device that is not so.
var Reserved = []Port{
	{Proto: "tcp", Port: 22}, {Proto: "tcp", Port: 6053}, {Proto: "udp", Port: 5353}, {Proto: "tcp", Port: 8928},
	{Proto: "tcp", Port: 8940}, {Proto: "tcp", Port: 8181}, {Proto: "tcp", Port: 5000}, {Proto: "udp", From: 6001, To: 6010},
	{Proto: "tcp", Port: 4070}, {Proto: "tcp", Port: 8554}, {Proto: "udp", Port: 3702}, {Proto: "udp", Port: 1900},
	{Proto: "tcp", Port: 7000}, {Proto: "udp", From: 319, To: 320}, {Proto: "udp", Port: 68}, {Proto: "udp", Port: 546},
	{Proto: "tcp", Port: 8443}, {Proto: "tcp", Port: 6638}, // 6638: the Echo 4th gen's and the Echo Plus 2nd gen's Zigbee and Thread radio
}

// Parse reads a catalog, as a device does, and checks every entry in it, refusing the whole file for
// one bad entry: a catalog is signed as a whole, and one that does not read as intended was not signed
// as intended. The one thing it leaves out rather than refuses is a format 2 version that requires a
// feature this build does not know (Addon.Skipped): that version is for a newer TECHO5, and is not
// read at all, so a field only it has is no reason to refuse the rest.
func Parse(b []byte) (Catalog, error) { return parse(b, true) }

// ParseKnown is Parse for the command that signs the catalog (cmd/mkcatalog), which is built from the
// newest TECHO5 and has to check every version it signs: a version requiring a feature it does not know
// is refused, not skipped.
func ParseKnown(b []byte) (Catalog, error) { return parse(b, false) }

func parse(b []byte, skip bool) (Catalog, error) {
	var c Catalog
	// The whole document is held to the strict reading first, skipped versions and all: one key given
	// twice, or in another case, or anything after the value, refuses it wherever it is.
	if err := checkKeys(b); err != nil {
		return c, fmt.Errorf("catalog: %w", err)
	}
	if !json.Valid(b) {
		return c, errors.New("catalog: not one JSON value")
	}
	var head struct {
		Format int `json:"format"`
	}
	if err := json.Unmarshal(b, &head); err != nil {
		return c, fmt.Errorf("catalog: %w", err)
	}
	var skipped map[int][]string
	if head.Format == Format {
		var err error
		if b, skipped, err = dropUnknown(b, skip); err != nil {
			return c, err
		}
	}
	if err := decodeStrict(b, &c); err != nil {
		return c, fmt.Errorf("catalog: %w", err)
	}
	for i, versions := range skipped {
		c.Addons[i].Skipped = versions
	}
	return c, c.Valid()
}

// dropUnknown takes out of a format 2 catalog every version that requires a feature this build does not
// know, before the rest is read strictly; with skip false it refuses the catalog for one instead. Only
// requires (and the version, to say which) is read from a version before it is dropped: whatever else
// it has is a newer TECHO5's to read. What is dropped is returned by the add-on's place in the list.
func dropUnknown(b []byte, skip bool) ([]byte, map[int][]string, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		return nil, nil, fmt.Errorf("catalog: %w", err)
	}
	var addons []map[string]json.RawMessage
	if raw, ok := top["addons"]; ok {
		if err := json.Unmarshal(raw, &addons); err != nil {
			return nil, nil, fmt.Errorf("catalog: the add-ons: %w", err)
		}
	}
	skipped := map[int][]string{}
	for i, a := range addons {
		raw, ok := a["versions"]
		if !ok {
			continue
		}
		var versions []json.RawMessage
		if err := json.Unmarshal(raw, &versions); err != nil {
			return nil, nil, fmt.Errorf("catalog: add-on %d's versions: %w", i+1, err)
		}
		kept := []json.RawMessage{}
		var id string
		_ = json.Unmarshal(a["id"], &id)
		seen := map[string]bool{}
		for _, v := range versions {
			var peek struct {
				Version  string          `json:"version"`
				Requires []string        `json:"requires"`
				Place    json.RawMessage `json:"place"`
			}
			if err := json.Unmarshal(v, &peek); err != nil {
				return nil, nil, fmt.Errorf("catalog: add-on %d's versions: %w", i+1, err)
			}
			// A version number is given once in an add-on, skipped or not: the card shows a skipped one's
			// number, and one that was also a version read would be two entries under one name.
			if seen[peek.Version] {
				return nil, nil, fmt.Errorf("catalog: %s %s is listed twice", id, peek.Version)
			}
			seen[peek.Version] = true
			unknown := slices.DeleteFunc(slices.Clone(peek.Requires), func(f string) bool { return slices.Contains(Features, f) })
			if len(unknown) == 0 {
				// A device without place1 refuses the whole catalog for the key, whatever it holds.
				if emptyValue(peek.Place) {
					return nil, nil, fmt.Errorf(`catalog: %s %s has an empty "place"; leave the key out`, id, peek.Version)
				}
				kept = append(kept, v)
				continue
			}
			// Nothing else of a skipped version is read, but its number is shown, so it is held to the
			// shape every version has.
			if err := update.ValidVersion(peek.Version); err != nil {
				return nil, nil, fmt.Errorf("catalog: %s %q: %w", id, peek.Version, err)
			}
			if !skip {
				return nil, nil, fmt.Errorf("catalog: %s %s requires %s, which this build does not know (%s)", id, peek.Version, strings.Join(unknown, ", "), strings.Join(Features, ", "))
			}
			skipped[i] = append(skipped[i], peek.Version)
		}
		if len(kept) == len(versions) {
			continue
		}
		if a["versions"], ok = marshalRaw(kept); !ok {
			return nil, nil, errors.New("catalog: rewriting the versions")
		}
	}
	if len(skipped) == 0 {
		return b, nil, nil
	}
	var ok bool
	if top["addons"], ok = marshalRaw(addons); !ok {
		return nil, nil, errors.New("catalog: rewriting the add-ons")
	}
	out, err := json.Marshal(top)
	return out, skipped, err
}

func marshalRaw(v any) (json.RawMessage, bool) {
	b, err := json.Marshal(v)
	return b, err == nil
}

// V1 is the catalog as a format 1 device is given it (catalog.json): every version that requires
// nothing, and every add-on with one left. Such a device refuses a whole catalog for one field it does
// not know, so a version that uses anything newer is left out of its copy, not written into it.
func (c Catalog) V1() Catalog {
	out := Catalog{Format: FormatV1, Serial: c.Serial, Expires: c.Expires, Addons: []Addon{}}
	for _, a := range c.Addons {
		var versions []Version
		for _, v := range a.Versions {
			if len(v.Requires) == 0 {
				versions = append(versions, v)
			}
		}
		if len(versions) == 0 {
			continue
		}
		a.Versions, a.Skipped = versions, nil
		out.Addons = append(out.Addons, a)
	}
	return out
}

// Valid checks the whole catalog.
func (c Catalog) Valid() error {
	switch {
	case c.Format == 0:
		return errors.New("catalog: no format")
	case c.Format > Format:
		return fmt.Errorf("catalog: format %d is newer than this build reads (%d)", c.Format, Format)
	case c.Serial <= 0:
		return errors.New("catalog: no serial")
	}
	seen := map[string]bool{}
	for _, a := range c.Addons {
		if seen[a.ID] {
			return fmt.Errorf("catalog: %s is listed twice", a.ID)
		}
		seen[a.ID] = true
		if err := a.valid(c.Format); err != nil {
			return err
		}
	}
	return nil
}

// valid checks one add-on and every version of it, in a catalog of the format given.
func (a Addon) valid(format int) error { return a.validWith(format, webLink) }

// validWith is valid with the rule its downloads' links are held to: webLink for the catalog, and for an
// entry of the owner's own fetched from their network, plainLink (ParseEntry).
func (a Addon) validWith(format int, link linkRule) error {
	switch {
	case !ValidID(a.ID):
		return fmt.Errorf("catalog: %q is not an add-on id (lowercase letters, digits and dashes)", a.ID)
	case strings.TrimSpace(a.Name) == "":
		return fmt.Errorf("catalog: %s has no name", a.ID)
	case strings.TrimSpace(a.Author) == "":
		return fmt.Errorf("catalog: %s has no author", a.ID)
	case strings.TrimSpace(a.Summary) == "":
		return fmt.Errorf("catalog: %s says nothing about what it does", a.ID)
	case !webLink(a.Repo):
		return fmt.Errorf("catalog: %s's repository is not an https link", a.ID)
	case a.Page != "" && !webLink(a.Page):
		return fmt.Errorf("catalog: %s's page is not an https link", a.ID)
	case len(a.Versions) == 0 && len(a.Skipped) == 0:
		return fmt.Errorf("catalog: %s has no versions", a.ID)
	}
	seen := map[string]bool{}
	for _, v := range a.Versions {
		if seen[v.Version] {
			return fmt.Errorf("catalog: %s %s is listed twice", a.ID, v.Version)
		}
		seen[v.Version] = true
		if err := v.validWith(a.ID, format, link); err != nil {
			return err
		}
	}
	return nil
}

func (v Version) valid(id string, format int) error { return v.validWith(id, format, webLink) }

func (v Version) validWith(id string, format int, link linkRule) error {
	what := id + " " + v.Version
	if err := update.ValidVersion(v.Version); err != nil {
		return fmt.Errorf("catalog: %s: %w", what, err)
	}
	if err := v.validRequires(what, format); err != nil {
		return err
	}
	if len(v.MinTECHO5) == 0 {
		return fmt.Errorf("catalog: %s names no family it runs on", what)
	}
	for family, min := range v.MinTECHO5 {
		if !slices.Contains(Families, family) {
			return fmt.Errorf("catalog: %s names %q, which is not a family (%s)", what, family, strings.Join(Families, ", "))
		}
		if err := update.ValidVersion(min); err != nil {
			return fmt.Errorf("catalog: %s's TECHO5 for %s: %w", what, family, err)
		}
	}
	for _, b := range v.Boards {
		if !v.namesBoard(b) {
			return fmt.Errorf("catalog: %s names board %q, which is not one of the families it names", what, b)
		}
	}
	if len(v.Binaries) == 0 {
		return fmt.Errorf("catalog: %s has no binaries", what)
	}
	for arch, b := range v.Binaries {
		if !slices.Contains(Arches, arch) {
			return fmt.Errorf("catalog: %s has a binary for %q, which is not an architecture (%s)", what, arch, strings.Join(Arches, ", "))
		}
		if err := pinned(b, link); err != nil {
			return fmt.Errorf("catalog: %s's %s binary: %w", what, arch, err)
		}
	}
	if err := v.validFiles(what, link); err != nil {
		return err
	}
	if v.Manifest != nil {
		if err := pinned(*v.Manifest, link); err != nil {
			return fmt.Errorf("catalog: %s's manifest: %w", what, err)
		}
	}
	if err := ValidPorts(v.Ports, v.Root); err != nil {
		return fmt.Errorf("catalog: %s: %w", what, err)
	}
	if err := v.validAPI(); err != nil {
		return fmt.Errorf("catalog: %s: %w", what, err)
	}
	if err := v.Assistant.ValidAssistantTools(id); err != nil {
		return fmt.Errorf("catalog: %s: %w", what, err)
	}
	if err := v.validIcon(); err != nil {
		return fmt.Errorf("catalog: %s: %w", what, err)
	}
	// A Dot has no screen to draw a page or a card on: a version that uses one is not for it, and its
	// owner would be asked to agree to a line that means nothing there.
	if _, dot := v.MinTECHO5["dot"]; dot && slices.Contains(v.Capabilities, addonapi.CapScreen) {
		return fmt.Errorf("catalog: %s uses the screen capability, and names the dot, which has no screen", what)
	}
	if _, dot := v.MinTECHO5["dot"]; dot && slices.Contains(v.Capabilities, addonapi.CapScreenSkin) {
		return fmt.Errorf("catalog: %s uses the screen.skin capability, and names the dot, which has no screen", what)
	}
	if _, dot := v.MinTECHO5["dot"]; dot && slices.Contains(v.Capabilities, addonapi.CapScreenStandIn) {
		return fmt.Errorf("catalog: %s uses the %s capability, and names the dot, which has no screen", what, addonapi.CapScreenStandIn)
	}
	if _, dot := v.MinTECHO5["dot"]; dot && slices.Contains(v.Capabilities, addonapi.CapScreenFace) {
		return fmt.Errorf("catalog: %s uses the %s capability, and names the dot, which has no screen", what, addonapi.CapScreenFace)
	}
	// A Dot serves no network libraries (addonhost): a version that uses library.read is not for it,
	// and its owner would be asked to agree to folders the device never mounts.
	if _, dot := v.MinTECHO5["dot"]; dot && slices.Contains(v.Capabilities, addonapi.CapLibraryRead) {
		return fmt.Errorf("catalog: %s uses the %s capability, and names the dot, which has no libraries", what, addonapi.CapLibraryRead)
	}
	// A Dot has no Radio page to list or play stations from: a version that uses radio.control is
	// not for it, and its owner would be asked to agree to a radio the device does not have.
	if _, dot := v.MinTECHO5["dot"]; dot && slices.Contains(v.Capabilities, addonapi.CapRadioControl) {
		return fmt.Errorf("catalog: %s uses the %s capability, and names the dot, which has no radio page", what, addonapi.CapRadioControl)
	}
	// Nor a screen to show a camera on.
	if _, dot := v.MinTECHO5["dot"]; dot && slices.Contains(v.Capabilities, addonapi.CapCameraView) {
		return fmt.Errorf("catalog: %s uses the %s capability, and names the dot, which has no screen", what, addonapi.CapCameraView)
	}
	// A version that names the skylight and holds the screen is refused: the Skylight's volume keys share
	// one ADC channel and are never reported down together, so a held screen could not be released from
	// the device, and daemons up to v1.6.65 refuse the whole catalog for one. A version for every board
	// reaches a Skylight all the same, and the device refuses it (Device.NoVolumeKeys, RunsOn).
	if slices.Contains(v.Boards, "skylight") && slices.Contains(v.Capabilities, addonapi.CapScreenHold) {
		return fmt.Errorf("catalog: %s uses the %s capability, and names the skylight, whose volume buttons cannot release a held screen", what, addonapi.CapScreenHold)
	}
	switch {
	case v.MemoryMB <= 0:
		return fmt.Errorf("catalog: %s gives no memory use", what)
	case v.TmpMB < 0 || v.TmpMB > MaxTmpMB:
		return fmt.Errorf("catalog: %s gives tmp_mb %d, not between 0 and %d", what, v.TmpMB, MaxTmpMB)
	case v.TmpMB > 0 && v.Root:
		return fmt.Errorf("catalog: %s runs as root and sets tmp_mb", what)
	case Hidden(v.Drawer) && !slices.Contains(v.Capabilities, addonapi.CapScreen):
		return fmt.Errorf(`catalog: %s says "drawer": false, and has no page (the screen capability)`, what)
	case v.Place != "" && !slices.Contains(addonapi.Pages, v.Place):
		return fmt.Errorf("catalog: %s places the add-on on %q, which is not one of %s", what, v.Place, strings.Join(addonapi.Pages, ", "))
	case v.Place != "" && len(v.Entities) == 0 && len(v.Commands) == 0:
		return fmt.Errorf(`catalog: %s sets "place" and lists no entities or commands`, what)
	case v.Looks && !slices.Contains(v.Capabilities, addonapi.CapScreenFace) && !slices.Contains(v.Capabilities, addonapi.CapScreenFull):
		return fmt.Errorf(`catalog: %s says "looks": true, which needs %s or %s`, what, addonapi.CapScreenFace, addonapi.CapScreenFull)
	case slices.Contains(v.Capabilities, addonapi.CapScreenStandIn) && len(v.StandsIn) == 0:
		return fmt.Errorf(`catalog: %s uses the %s capability and names no page in "stands_in"`, what, addonapi.CapScreenStandIn)
	case len(v.StandsIn) > 0 && !slices.Contains(v.Capabilities, addonapi.CapScreenStandIn):
		return fmt.Errorf(`catalog: %s names "stands_in", which needs the %s capability`, what, addonapi.CapScreenStandIn)
	case v.DiskMB <= 0:
		return fmt.Errorf("catalog: %s gives no disk use", what)
	}
	if err := addonapi.ValidStandsIn(v.StandsIn); err != nil {
		return fmt.Errorf("catalog: %s: %w", what, err)
	}
	return nil
}

// uses is the features the version's fields use, which it has to require.
func (v Version) uses() []string {
	var f []string
	if len(v.Files) > 0 {
		f = append(f, "files")
	}
	if v.API > 0 || len(v.Capabilities) > 0 || len(v.Commands) > 0 || len(v.Entities) > 0 {
		f = append(f, addonapi.LevelAPI1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapScreen) || v.Icon != "" {
		f = append(f, addonapi.LevelScreen1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapVoiceEvents) || slices.Contains(v.Capabilities, addonapi.CapVoiceTranscripts) ||
		slices.Contains(v.Capabilities, addonapi.CapHARead) || slices.Contains(v.Capabilities, addonapi.CapHACall) ||
		len(v.HARead) > 0 || len(v.HACall) > 0 {
		f = append(f, addonapi.LevelVoice1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapAnswerEntities) {
		f = append(f, addonapi.LevelAnswer1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapScreenHold) {
		f = append(f, addonapi.LevelHold1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapPanel) {
		f = append(f, addonapi.LevelPanel1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapVideoStream) {
		f = append(f, addonapi.LevelVideoStream1)
	}
	if v.TmpMB > 0 {
		f = append(f, addonapi.LevelTmp1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapTurnStyle) {
		f = append(f, addonapi.LevelTurn1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapSoundTone) {
		f = append(f, addonapi.LevelSound1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapVolumeSet) {
		f = append(f, addonapi.LevelVolume1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapButtonsClaim) {
		f = append(f, addonapi.LevelClaim1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapWeatherRead) {
		f = append(f, addonapi.LevelWeather1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapCalendarRead) {
		f = append(f, addonapi.LevelCalendar1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapCameraView) {
		f = append(f, addonapi.LevelCamera1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapBLEConnect) || len(v.BLE) > 0 {
		f = append(f, addonapi.LevelBLE1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapListenLonger) {
		f = append(f, addonapi.LevelListen1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapTalk) || v.Talk != nil {
		f = append(f, addonapi.LevelTalk1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapSoundUpload) {
		f = append(f, addonapi.LevelUpload1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapMicListen) {
		f = append(f, addonapi.LevelMic1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapWakeDetect) {
		f = append(f, addonapi.LevelWake1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapAudioPlay) {
		f = append(f, addonapi.LevelAudio1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapNowPlaying) {
		f = append(f, addonapi.LevelNowPlaying1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapAssistant) || v.Assistant != nil {
		f = append(f, addonapi.LevelAssistant1)
	}
	if slices.ContainsFunc(v.Entities, func(e string) bool { return strings.HasPrefix(e, addonapi.DomainText+".") }) {
		f = append(f, addonapi.LevelText1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapScreenSkin) {
		f = append(f, addonapi.LevelSkin1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapScreenFace) {
		f = append(f, addonapi.LevelFace1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapScreenStandIn) || len(v.StandsIn) > 0 {
		f = append(f, addonapi.LevelStandin1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapRadioControl) {
		f = append(f, addonapi.LevelRadio1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapScreenFull) || Hidden(v.Drawer) {
		f = append(f, addonapi.LevelPage1)
	}
	if v.Place != "" {
		f = append(f, addonapi.LevelPlace1)
	}
	if v.Looks {
		f = append(f, addonapi.LevelLook1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapLibraryRead) || len(v.Libraries) > 0 {
		f = append(f, addonapi.LevelLibrary1)
	}
	if slices.Contains(v.Capabilities, addonapi.CapButtons) || slices.Contains(v.Capabilities, addonapi.CapDeviceState) ||
		slices.Contains(v.Capabilities, addonapi.CapAlarmsRead) {
		f = append(f, addonapi.LevelDevice1)
	}
	for _, b := range v.Boards {
		if slices.Contains(newerBoards, b) {
			f = append(f, featureBoards2)
			break
		}
	}
	for _, b := range v.Boards {
		if slices.Contains(newerBoards3, b) {
			f = append(f, featureBoards3)
			break
		}
	}
	for _, b := range v.Boards {
		if slices.Contains(newerBoards4, b) {
			f = append(f, featureBoards4)
			break
		}
	}
	for _, b := range v.Boards {
		if slices.Contains(newerBoards5, b) {
			f = append(f, featureBoards5)
			break
		}
	}
	for _, b := range v.Boards {
		if slices.Contains(newerBoards6, b) {
			f = append(f, featureBoards6)
			break
		}
	}
	return f
}

// mayRequire is whether the version may require f without a field of its own that uses it: device1
// beside voice.events (for stage 4's turn and near_miss events, which come with voice.events and no
// capability of their own), turn2 beside turn.style (for a look whose runtime turn.pack relies on
// turn2 fields, which the catalog cannot infer), and card1 beside the screen (for a card set at run
// time in a form, as a line card, which the catalog cannot infer either).
func (v Version) mayRequire(f string) bool {
	switch f {
	case addonapi.LevelDevice1:
		return slices.Contains(v.Capabilities, addonapi.CapVoiceEvents)
	case addonapi.LevelTurn2:
		return slices.Contains(v.Capabilities, addonapi.CapTurnStyle)
	case addonapi.LevelCard1:
		return slices.Contains(v.Capabilities, addonapi.CapScreen)
	case addonapi.LevelFace2:
		// "face": {"timers": true} is in addon.json, which the catalog cannot see.
		return slices.Contains(v.Capabilities, addonapi.CapScreenFace) && slices.Contains(v.Capabilities, addonapi.CapAlarmsRead)
	case addonapi.LevelLook2:
		// A picture that takes a tap is in a canvas scene, which the catalog cannot see: a version with
		// looks may say it needs one.
		return v.Looks
	case addonapi.LevelCategory1:
		// Only the manifest lists categories, so the catalog cannot infer it; Manifest.Matches holds
		// the manifest to it.
		return len(v.Entities) > 0
	}
	return false
}

// ValidIcon reports whether name is an icon this build can draw as an add-on's mark: spelled as the
// catalog spells one (IconSpelled), and the name of an icon in the Material Design Icons this build draws
// (lib/mdi). mkcatalog holds every icon to it (Publishable), so a catalog is never signed with a mark a
// device would draw empty; a device reading a catalog only spells it (IconSpelled), and draws the add-on's
// initials for an icon its font does not have, so a catalog signed against a newer font than an older
// device's is not refused there whole.
func ValidIcon(name string) bool {
	if !IconSpelled(name) {
		return false
	}
	_, known := mdi.Rune(strings.TrimPrefix(name, "mdi:"))
	return known
}

// IconSpelled reports whether name is spelled as an icon the catalog may give an add-on: "mdi:" and an
// icon's name as Material Design Icons names one. Not "hass:", Home Assistant's old name for the same set,
// nor a bare name: one spelling, as the reviewer reads it.
func IconSpelled(name string) bool {
	bare, ok := strings.CutPrefix(name, "mdi:")
	return ok && iconBare.MatchString(bare)
}

// iconBare is an icon's name after "mdi:", as the set names its icons.
var iconBare = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// validIcon checks a version's icon: a known one, and only on a version with a page to mark.
func (v Version) validIcon() error {
	switch {
	case v.Icon == "":
		return nil
	case !IconSpelled(v.Icon):
		return fmt.Errorf("its icon %q is not mdi: and the name of a Material Design Icons icon", v.Icon)
	case !slices.Contains(v.Capabilities, addonapi.CapScreen):
		return errors.New("it has an icon without the screen capability, and so no tile or page for it to mark")
	}
	return nil
}

// Publishable holds a catalog to what is checked before it is signed, beyond what every device checks
// as it reads one (Parse): each version's icon is one this build's icon font has (ValidIcon), so no
// device of this build draws an empty mark; and each add-on's name has no control character, nor one
// that is not seen or reorders the words around it (addonapi.HasHidden), as it is drawn on the screen
// beside the add-on's page and card. A device does not refuse a catalog for either, which would leave
// it with no catalog at all over one entry: it draws the initials for an icon it lacks, and the name
// without what it should not hold.
func (c Catalog) Publishable() error {
	for _, a := range c.Addons {
		if addonapi.HasHidden(a.Name) {
			return fmt.Errorf("catalog: %s's name %q holds a control character, or one that is not seen or reorders the words around it", a.ID, a.Name)
		}
		for _, v := range a.Versions {
			if v.Icon != "" && !ValidIcon(v.Icon) {
				return fmt.Errorf("catalog: %s %s's icon %q is not one this build's icon font has", a.ID, v.Version, v.Icon)
			}
		}
	}
	return nil
}

// refPattern is an entity as the catalog lists it, domain and id.
var refPattern = regexp.MustCompile(`^[a-z_]+\.[a-z][a-z0-9_]{0,31}$`)

// validAPI checks what a version lists of the add-on API, as its manifest's validAPI does: the level,
// the capabilities, and the commands and entities there exactly when their capabilities are.
func (v Version) validAPI() error {
	declares := len(v.Capabilities) > 0 || len(v.Commands) > 0 || len(v.Entities) > 0 || len(v.HARead) > 0 || len(v.HACall) > 0 ||
		len(v.BLE) > 0 || len(v.Libraries) > 0 || v.Assistant != nil || v.Talk != nil
	switch {
	case v.API == 0 && declares:
		return errors.New("it lists capabilities, commands or entities without an api level")
	case v.API == 0:
		return nil
	case v.API != addonapi.Version:
		return fmt.Errorf("API level %d is not one this build speaks (%d)", v.API, addonapi.Version)
	case v.Root:
		return errors.New("an add-on that runs as root cannot use the API")
	}
	if err := ValidCapabilities(v.Capabilities); err != nil {
		return err
	}
	has := func(c string) bool { return slices.Contains(v.Capabilities, c) }
	switch {
	case has(addonapi.CapCommands) != (len(v.Commands) > 0):
		return errors.New("commands are listed with the commands capability, and only with it")
	case has(addonapi.CapEntities) != (len(v.Entities) > 0):
		return errors.New("entities are listed with the entities capability, and only with it")
	case len(v.Commands) > addonapi.MaxCommands:
		return fmt.Errorf("it lists %d commands, more than %d", len(v.Commands), addonapi.MaxCommands)
	case len(v.Entities) > addonapi.MaxEntities:
		return fmt.Errorf("it lists %d entities, more than %d", len(v.Entities), addonapi.MaxEntities)
	case has(addonapi.CapHARead) != (len(v.HARead) > 0):
		return errors.New("ha_read is listed with the ha.read capability, and only with it")
	case has(addonapi.CapHACall) != (len(v.HACall) > 0):
		return errors.New("ha_call is listed with the ha.call capability, and only with it")
	case has(addonapi.CapBLEConnect) != (len(v.BLE) > 0):
		return errors.New("ble is listed with the ble.connect capability, and only with it")
	case has(addonapi.CapLibraryRead) != (len(v.Libraries) > 0):
		return errors.New("libraries are listed with the library.read capability, and only with it")
	case has(addonapi.CapAssistant) != (v.Assistant != nil):
		return errors.New("assistant is listed with the assistant capability, and only with it")
	case has(addonapi.CapTalk) != (v.Talk != nil):
		return errors.New("talk is listed with the talk capability, and only with it")
	}
	if err := v.Talk.Valid(); err != nil {
		return err
	}
	if err := v.Assistant.Valid(v.Commands); err != nil {
		return err
	}
	if err := addonapi.ValidLibraryUses(v.Libraries); err != nil {
		return err
	}
	if err := addonapi.ValidHARead(v.HARead); err != nil {
		return err
	}
	if err := addonapi.ValidHACall(v.HACall); err != nil {
		return err
	}
	if err := addonapi.ValidBLENames(v.BLE); err != nil {
		return err
	}
	for i, c := range v.Commands {
		if !addonapi.ValidName(c) || slices.Contains(v.Commands[:i], c) {
			return fmt.Errorf("the command %q is not a name, or is listed twice", c)
		}
	}
	for i, e := range v.Entities {
		domain, _, _ := strings.Cut(e, ".")
		if !refPattern.MatchString(e) || !slices.Contains(addonapi.EntityDomains, domain) || slices.Contains(v.Entities[:i], e) {
			return fmt.Errorf("the entity %q is not domain.id of a domain an add-on may have, or is listed twice", e)
		}
	}
	if has(addonapi.CapScreenHold) && len(v.Commands) == 0 && !slices.ContainsFunc(v.Entities, func(e string) bool {
		return strings.HasPrefix(e, addonapi.DomainSwitch+".")
	}) {
		return fmt.Errorf("%s needs a command or a switch entity, so Home Assistant can turn it on and off", addonapi.CapScreenHold)
	}
	return nil
}

// validRequires checks what a version requires against what it uses. Format 1 has no requires, nor any
// field that would need one: a format 1 device cannot read either. In format 2 each requirement is a
// feature this build knows, named once; each feature the version uses is required, so a device that
// does not know it skips the version rather than reading it without the part it cannot see; and
// nothing is required that is not used, which would keep the version from format 1 devices for nothing.
func (v Version) validRequires(what string, format int) error {
	uses := v.uses()
	if format < Format {
		switch {
		case len(v.Requires) > 0:
			return fmt.Errorf("catalog: %s requires %s, which format %d cannot say", what, strings.Join(v.Requires, ", "), format)
		case len(uses) > 0:
			return fmt.Errorf("catalog: %s uses %s, which format %d cannot carry", what, strings.Join(uses, ", "), format)
		}
		return nil
	}
	for i, f := range v.Requires {
		switch {
		case !slices.Contains(Features, f):
			return fmt.Errorf("catalog: %s requires %q, which this build does not know (%s)", what, f, strings.Join(Features, ", "))
		case slices.Contains(v.Requires[:i], f):
			return fmt.Errorf("catalog: %s requires %s twice", what, f)
		case !slices.Contains(uses, f) && !v.mayRequire(f):
			return fmt.Errorf("catalog: %s requires %s but does not use it, which would keep it from older devices for nothing", what, f)
		}
	}
	for _, f := range uses {
		if !slices.Contains(v.Requires, f) {
			return fmt.Errorf("catalog: %s uses %s but does not require it: a device that does not know %s would read the version without them", what, f, f)
		}
	}
	return nil
}

// namesBoard is whether board is a board of one of the families the version names.
func (v Version) namesBoard(board string) bool {
	for family := range v.MinTECHO5 {
		if slices.Contains(Boards[family], board) {
			return true
		}
	}
	return false
}

// linkRule is what a download's link is held to.
type linkRule func(string) bool

// pinned is a download described well enough to be checked: a link (https, by the catalog's rule), a
// hash and a size.
func pinned(b update.Binary, link linkRule) error {
	switch {
	case !link(b.URL):
		return errors.New("its url is not an https link")
	case len(b.SHA256) != 64 || strings.Trim(b.SHA256, "0123456789abcdef") != "":
		return errors.New("its sha256 is not 64 lowercase hex characters")
	case b.Size <= 0:
		return errors.New("it gives no size")
	}
	return nil
}

func webLink(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != ""
}

// ValidPorts checks what an add-on asks to have opened: tcp or udp, a port or a range, each with a
// reason, none of TECHO5's own, and none below 1024 for an add-on that does not run as root, which
// could not listen there.
func ValidPorts(ports []Port, root bool) error {
	for i, p := range ports {
		lo, hi := p.Range()
		switch {
		case p.Proto != "tcp" && p.Proto != "udp":
			return fmt.Errorf("port %d: %q is not tcp or udp", i+1, p.Proto)
		case p.Port != 0 && (p.From != 0 || p.To != 0):
			return fmt.Errorf("port %d: give a port or a range, not both", i+1)
		case lo < 1 || hi > 65535 || lo > hi:
			return fmt.Errorf("port %d: %s is not a port or a range of them", i+1, p)
		case p.Port == 0 && lo == hi:
			return fmt.Errorf("port %d: a range of one port is a port", i+1)
		case strings.TrimSpace(p.Why) == "":
			return fmt.Errorf("port %d: %s says nothing about why it is needed", i+1, p)
		case lo < 1024 && !root:
			return fmt.Errorf("port %d: %s is below 1024, which only a program running as root can listen on", i+1, p)
		}
		for _, r := range Reserved {
			if p.Overlaps(r) {
				return fmt.Errorf("port %d: %s is TECHO5's own", i+1, p)
			}
		}
		for _, q := range ports[:i] {
			if p.Overlaps(q) {
				return fmt.Errorf("port %d: %s is asked for twice", i+1, p)
			}
		}
	}
	return nil
}

// Range is the ports as a range, a single port being a range of one.
func (p Port) Range() (lo, hi int) {
	if p.Port != 0 {
		return p.Port, p.Port
	}
	return p.From, p.To
}

// Overlaps is whether two entries share a port of the same protocol.
func (p Port) Overlaps(q Port) bool {
	if p.Proto != q.Proto {
		return false
	}
	plo, phi := p.Range()
	qlo, qhi := q.Range()
	return plo <= qhi && qlo <= phi
}

// Covers is whether every port of q is one of p's.
func (p Port) Covers(q Port) bool {
	if p.Proto != q.Proto {
		return false
	}
	plo, phi := p.Range()
	qlo, qhi := q.Range()
	return plo <= qlo && qhi <= phi
}

// String is the port as the card and the firewall write it: "32500/tcp", "32410-32414/udp".
func (p Port) String() string {
	lo, hi := p.Range()
	if lo == hi {
		return fmt.Sprintf("%d/%s", lo, p.Proto)
	}
	return fmt.Sprintf("%d-%d/%s", lo, hi, p.Proto)
}

// Listed is whether the add-on is still listed, and the version with it.
func (a Addon) Listed(v Version) bool { return a.Withdrawn == "" && v.Withdrawn == "" }

// Find is the add-on with this id.
func (c Catalog) Find(id string) (Addon, bool) {
	for _, a := range c.Addons {
		if a.ID == id {
			return a, true
		}
	}
	return Addon{}, false
}

// Version is the entry for one version.
func (a Addon) Version(version string) (Version, bool) {
	for _, v := range a.Versions {
		if v.Version == version {
			return v, true
		}
	}
	return Version{}, false
}

// Device is what a version is checked against: the family of this build, its board, the TECHO5
// version it runs, and its architecture.
type Device struct {
	Family, Board, Running, Arch string
	// NoVolumeKeys: the device cannot release a held screen from its buttons (the Skylight Calendar 15,
	// whose two volume keys share one ADC channel and are never reported down together), so an add-on
	// that holds the screen is not for it.
	NoVolumeKeys bool
}

// RunsOn says whether the version can be installed on the device, and when it cannot, why, in words
// for the card.
func (v Version) RunsOn(d Device) (bool, string) {
	min, ok := v.MinTECHO5[d.Family]
	if !ok {
		return false, "not made for this kind of device"
	}
	if len(v.Boards) > 0 && !slices.Contains(v.Boards, d.Board) {
		return false, "not made for this model"
	}
	if (d.NoVolumeKeys || d.Board == "skylight") && slices.Contains(v.Capabilities, addonapi.CapScreenHold) {
		return false, "holds the screen, and this device's volume buttons cannot release it"
	}
	if _, ok := v.Binaries[d.Arch]; !ok {
		return false, "no build of it for this device's processor (" + d.Arch + ")"
	}
	if older(d.Running, min) {
		return false, "needs TECHO5 " + min + " or later"
	}
	if v.Manifest == nil {
		return false, "its release does not carry its manifest yet, so it cannot be installed"
	}
	return true, ""
}

// older is whether running ranks below min. A development build is not held back: an unstamped one is
// v0.0.0-dev, which ranks below every release (layout.Version), and one that cannot be ranked at all is
// left to whoever presses Install, as update.Newer leaves it. Both are somebody trying a build, who
// would otherwise be told every add-on needs a newer TECHO5.
func older(running, min string) bool {
	return running != min && update.Newer(min, running) && update.Newer(running, "v0.0.1")
}

// Newest is the newest version that is listed and runs on the device, if there is one.
func (a Addon) Newest(d Device) (Version, bool) {
	var best Version
	found := false
	if a.Withdrawn != "" {
		return best, false
	}
	for _, v := range a.Versions {
		if v.Withdrawn != "" {
			continue
		}
		if ok, _ := v.RunsOn(d); !ok {
			continue
		}
		if !found || (v.Version != best.Version && update.Newer(v.Version, best.Version)) {
			best, found = v, true
		}
	}
	return best, found
}

// Latest is the newest version listed at all, whether or not it runs on the device: the card shows it
// grayed out with the reason when nothing runs.
func (a Addon) Latest() (Version, bool) {
	var best Version
	found := false
	for _, v := range a.Versions {
		if v.Withdrawn != "" {
			continue
		}
		if !found || (v.Version != best.Version && update.Newer(v.Version, best.Version)) {
			best, found = v, true
		}
	}
	return best, found
}

// Asks is what an add-on asks of the device beyond being run: what the owner agrees to with the box.
// Files are the extra files its build for this device brings, by name and hash: what is put on the
// device beside the program is agreed to as the program is, so a new or changed one asks again.
//
// Capabilities, Commands and Entities are what it uses of the add-on API: a new capability, command or
// entity asks again, as a new port does.
type Asks struct {
	Ports        []Port    `json:"ports"`
	Root         bool      `json:"root"`
	Files        []FilePin `json:"files,omitempty"`
	Capabilities []string  `json:"capabilities,omitempty"`
	Commands     []string  `json:"commands,omitempty"`
	Entities     []string  `json:"entities,omitempty"`
	HARead       []string  `json:"ha_read,omitempty"`
	HACall       []string  `json:"ha_call,omitempty"`
	// BLE is the Bluetooth LE devices it may connect to, by name; a new one asks again.
	BLE []string `json:"ble,omitempty"`
	// Libraries are the library folders' uses, as "id: what it is for"; a new or changed use asks
	// again.
	Libraries []string `json:"libraries,omitempty"`
	// Assistant is the commands the voice assistant may call, and Sends what they send out and to whom:
	// other words for it ask again, whatever they say.
	Assistant []string `json:"assistant,omitempty"`
	Sends     string   `json:"sends,omitempty"`
	// TalkSends is where the sound of a live voice turn goes; other words for it ask again too.
	TalkSends string `json:"talk_sends,omitempty"`
}

// FilePin is an extra file as it was agreed to.
type FilePin struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

// Asks is what this version asks of a device of the architecture arch.
func (v Version) Asks(arch string) Asks {
	a := Asks{Ports: slices.Clone(v.Ports), Root: v.Root, Capabilities: slices.Clone(v.Capabilities),
		Commands: slices.Clone(v.Commands), Entities: slices.Clone(v.Entities),
		HARead: slices.Clone(v.HARead), HACall: slices.Clone(v.HACall), BLE: slices.Clone(v.BLE), Assistant: v.Assistant.Names()}
	if v.Assistant != nil {
		a.Sends = v.Assistant.Sends
	}
	if v.Talk != nil {
		a.TalkSends = v.Talk.Sends
	}
	for _, u := range v.Libraries {
		a.Libraries = append(a.Libraries, u.ID+": "+u.For)
	}
	for _, f := range v.FilesFor(arch) {
		a.Files = append(a.Files, FilePin{Name: f.Name, SHA256: f.SHA256})
	}
	return a
}

// More is what a asks that was not agreed to in before, in words for the card: each port not covered
// by one agreed to, root when it was not, and each extra file not agreed to as it is now. Nothing means
// the box need not be asked again.
func (a Asks) More(before Asks) []string {
	var more []string
	if a.Root && !before.Root {
		more = append(more, "to run as root")
	}
	for _, p := range a.Ports {
		covered := false
		for _, q := range before.Ports {
			if q.Covers(p) {
				covered = true
				break
			}
		}
		if !covered {
			more = append(more, "port "+p.String())
		}
	}
	for _, f := range a.Files {
		i := slices.IndexFunc(before.Files, func(g FilePin) bool { return g.Name == f.Name })
		switch {
		case i < 0:
			more = append(more, "the extra file "+f.Name)
		case before.Files[i].SHA256 != f.SHA256:
			more = append(more, "a changed "+f.Name)
		}
	}
	for _, c := range a.Capabilities {
		if !slices.Contains(before.Capabilities, c) {
			more = append(more, "the "+c+" capability")
		}
	}
	for _, c := range a.Commands {
		if !slices.Contains(before.Commands, c) {
			more = append(more, "the command "+c)
		}
	}
	for _, e := range a.Entities {
		if !slices.Contains(before.Entities, e) {
			more = append(more, "the entity "+e)
		}
	}
	for _, r := range a.HARead {
		if !slices.Contains(before.HARead, r) {
			more = append(more, "reading "+r+" from Home Assistant")
		}
	}
	for _, c := range a.HACall {
		if !slices.Contains(before.HACall, c) {
			more = append(more, "the Home Assistant action "+c)
		}
	}
	for _, n := range a.BLE {
		if !slices.Contains(before.BLE, n) {
			more = append(more, "connecting to the Bluetooth device "+n)
		}
	}
	for _, l := range a.Libraries {
		if !slices.Contains(before.Libraries, l) {
			more = append(more, "a library folder for "+l)
		}
	}
	for _, c := range a.Assistant {
		if !slices.Contains(before.Assistant, c) {
			more = append(more, "the assistant running "+c)
		}
	}
	if a.Sends != "" && a.Sends != before.Sends {
		more = append(more, "what it sends out: "+a.Sends)
	}
	if a.TalkSends != "" && a.TalkSends != before.TalkSends {
		more = append(more, "where the sound goes: "+a.TalkSends)
	}
	return more
}

// OnlyHARead is whether the only thing a asks beyond what was agreed to in before is more Home
// Assistant entities to read (ha_read): at least one new entity, and nothing else new. Anything else,
// even one more port, makes it false; something taken away does not. An add-on that may call actions
// (ha_call) never counts: a call may act on any entity the add-on reads, so a new read is a new target
// for its actions too (a lock it may unlock), which "reading" would not tell the owner.
func (a Asks) OnlyHARead(before Asks) bool {
	if len(a.HACall) > 0 {
		return false
	}
	rest := a
	rest.HARead = nil
	return len(a.More(before)) > 0 && len(rest.More(before)) == 0
}

// OnlyOrdinary is whether everything a asks beyond what was agreed to in before is ordinary: at least one
// new command, entity, Home Assistant entity to read or capability that ordinary says is one, and
// nothing else new. As in OnlyHARead, a new read does not count for an add-on that may call actions.
func (a Asks) OnlyOrdinary(before Asks, ordinary func(capability string) bool) bool {
	if len(a.HACall) > 0 && len((Asks{HARead: a.HARead}).More(before)) > 0 {
		return false
	}
	rest := a
	rest.Commands, rest.Entities, rest.HARead = nil, nil, nil
	rest.Capabilities = slices.DeleteFunc(slices.Clone(a.Capabilities), ordinary)
	return len(a.More(before)) > 0 && len(rest.More(before)) == 0
}

// Same is whether two lists of ports open the same ports, in any order.
func Same(a, b []Port) bool {
	if len(a) != len(b) {
		return false
	}
	for _, p := range a {
		found := false
		for _, q := range b {
			if p.Proto == q.Proto && p.Port == q.Port && p.From == q.From && p.To == q.To {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
