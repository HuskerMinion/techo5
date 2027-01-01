package diag

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
	"github.com/HuskerMinion/techo5/echod/internal/feature/btaudio"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timezone"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/redact"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

// The diagnostics bundle: everything worth having when something is wrong, with the private parts
// already taken out.
//
// Asking somebody for a log means asking them to read it first and remove their own address, their
// Wi-Fi, their serial number and whatever else is in there. Most people will not, and the ones who
// do will get it wrong once. So the device does it: lib/redact runs over everything here before it
// is written, and the values it knows about — this device's name, its network, its serial — are
// named to it rather than left to a pattern.
//
// It is a plain text file, because somebody has to read it in an issue.

// logTail is how much of the daemon's log goes in: enough to hold what just happened.
const logTail = 400

// wakeTail is how many of the log's wake word lines go in, from the whole of the log file: a device
// that wakes by mistake did it hours ago as often as just now, and the last few hundred lines are long
// past it. The file keeps earlier runs (it is only started again when it is over 5 MB as the daemon
// starts), so the times in it can go back to zero partway through.
const wakeTail = 100

// Redactor is what takes the private parts out of the device's text before it goes to anybody: the
// device's name, its serial, its Wi-Fi networks and the Bluetooth devices it knows, and the patterns
// every redactor has. The diagnostics download and anything else that hands out the log use the same one.
func Redactor() *redact.Redactor {
	r := redact.New()
	c := config.Get()
	r.Known("device", c.Device.Name)
	// The other devices in the house, as the log names them (sharing settings, announcing): a device is
	// often named for a room or for whoever has it.
	for _, name := range otherDevices(c) {
		if !commonName(name) {
			r.Known("device", name)
		}
	}
	r.Known("serial", serial())
	for _, ssid := range wifi.Saved() {
		r.Known("wifi", ssid)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if st := wifi.Current(ctx); st.SSID != "" {
		r.Known("wifi", st.SSID)
	}
	// Bluetooth devices and the phones playing here are often named after whoever owns them, and the
	// log names them.
	for _, name := range btaudio.Get().PairedNames() {
		r.Known("bluetooth", name)
	}
	if from, ok := phonePlaying(media.Get().Receiving()); ok {
		r.Known("bluetooth", from)
	}
	// The phones that have cast here are named by their owners, and the log says each one.
	for _, name := range castNames() {
		if !commonName(name) && name != "A phone" {
			r.Known("phone", name)
		}
	}
	// This device's name and address on its tailnet (feature/tailscale): the name is often a person's
	// or a room's, and the tailnet's own name is part of it.
	for _, name := range TailnetNames() {
		if strings.TrimSpace(name) != "" {
			r.Known("tailnet", name)
		}
	}
	// A Snapcast server named on the home network (feature/snapcast logs it): the address pattern
	// catches only a numeric one.
	if host := snapcastHost(c.Snapcast.Server); host != "" {
		r.Known("host", host)
	}
	// The slideshow's photo sources, folders left out and photos or folders hidden: media ids are paths
	// in someone's library, and their folder names are often people's or places'. Built-in sources
	// with no path (device:photos, immich:all) say nothing and stay.
	sl := c.Home.Slideshow
	for _, id := range slices.Concat([]string{sl.Source}, sl.Sources, sl.Hidden) {
		if strings.Contains(id, "/") {
			r.Known("photos", id)
		}
	}
	// Folders left out are paths relative to each source, often a bare name ("Grandma"): each one, and
	// each piece of it between slashes and wildcards, since a pattern such as "Grandma*/2019" never
	// appears whole in a path the log names ("Grandma 2024/2019").
	// The slideshow matches them without regard to case, so they are taken out whatever their case.
	// A year or other number is nobody's name and is everywhere else in the log (every timestamp), a
	// whole pattern with a wildcard never appears in a log line as it is, and a file extension (.jpg
	// from *.jpg) names nobody: none of those is taken out.
	keep := func(v string) bool {
		return strings.Trim(v, "0123456789") != "" && !strings.HasPrefix(v, ".")
	}
	for _, ex := range sl.Exclude {
		if keep(ex) && !strings.Contains(ex, "*") {
			r.KnownFold("photos", ex)
		}
		for piece := range strings.FieldsFuncSeq(ex, func(c rune) bool { return c == '/' || c == '*' }) {
			if keep(piece) {
				r.KnownFold("photos", piece)
			}
		}
	}
	// The phone book's names are often people's, and a turn's transcript in the log can carry one.
	for _, c := range phone.Get().Contacts() {
		for _, name := range c.Names() {
			if !commonName(name) {
				r.Known("contact", name)
			}
		}
	}
	// The secrets themselves, in case a line ever carries one: the patterns only catch a secret that
	// says what it is. Home Assistant's tokens too, which the panel's whole log could carry bare.
	for _, s := range append(secrets(c), hass.Get().Secrets()...) {
		if len([]rune(strings.TrimSpace(s))) >= shortestSecret {
			r.Known("secret", s)
		}
	}
	return r
}

// TailnetNames is this device's name and address on its tailnet, set by feature/tailscale, which
// this package cannot import.
var TailnetNames = func() []string { return nil }

// commonName is a device name too short, or too common a word, to take out wherever it appears: a
// device named Show would take the word out of the whole bundle.
func commonName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "show", "spot", "echo", "dot", "home", "house", "main", "speaker", "device", "screen", "radio":
		return true
	}
	return len(strings.TrimSpace(name)) < 4
}

// otherDevices is the names of the other devices this one knows: those on the network now, and those
// shared settings are linked with, asked about or came from.
func otherDevices(c config.Config) []string {
	var names []string
	for _, p := range announce.AllPeers() {
		names = append(names, p.Name)
	}
	s := c.Share
	for _, list := range s.Links {
		names = append(names, list...)
	}
	for _, list := range s.Waiting {
		names = append(names, list...)
	}
	for _, fr := range s.From {
		names = append(names, fr.Device)
	}
	for _, r := range append(append([]config.ShareRequest(nil), s.Requests...), s.Declined...) {
		names = append(names, r.Device)
	}
	return names
}

// secrets is the settings that are secrets in themselves, and the logins in the go2rtc server's address
// and in the talk-back cameras' addresses, those of them long enough to take out. A short one is left:
// replacing "admin" or a short house word wherever it appears would take words out all over the bundle,
// and show where the word is.
func secrets(c config.Config) []string {
	all := []string{c.CamStream.Pass, c.Remote.Secret, c.Home.HouseWord, c.Home.Immich.Key, c.Wake.Send.Token, c.Home.Reolink.Pass,
		c.Brain.Key, c.Dashboard.Key, c.MusicAssistant.Token, c.Deck.OBS.Password, c.Realtime.Key, c.Realtime.MCPToken,
		c.Security.ScreenKey, c.Security.BabyKey, c.Security.LockPIN, c.TalkBack.Pass, c.Cast.Key}
	for _, pc := range c.Deck.Computers {
		all = append(all, pc.Key) // each computer's pairing key
	}
	addrs := []string{c.Home.Go2RTC.Base}
	for _, m := range []map[string]string{c.TalkBack.Cameras, c.TalkBack.Pictures} {
		for _, a := range m {
			addrs = append(addrs, a)
		}
	}
	for _, a := range addrs {
		if u, err := url.Parse(a); err == nil && u.User != nil {
			pass, _ := u.User.Password()
			all = append(all, u.User.Username(), pass)
		}
	}
	var s []string
	for _, v := range all {
		if len([]rune(strings.TrimSpace(v))) >= shortestSecret {
			s = append(s, v)
		}
	}
	return s
}

// shortestSecret is how long a secret has to be to be taken out of the bundle wherever it appears.
const shortestSecret = 8

// Bundle is the whole thing as text, ready to be sent to somebody.
func Bundle() string {
	r := Redactor()
	c := config.Get()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var b strings.Builder
	section := func(title string, body string) {
		fmt.Fprintf(&b, "\n=== %s ===\n", title)
		body = strings.TrimRight(body, "\n")
		if body == "" {
			body = "(nothing)"
		}
		b.WriteString(body + "\n")
	}

	fmt.Fprintf(&b, "TECHO5 diagnostics, %s\n", time.Now().Format(time.RFC3339))
	fmt.Fprintf(&b, "Addresses, names, keys and serial numbers have been replaced.\n")

	device := []string{
		"model: " + layout.Model,
		"board: " + layout.Board,
		"version: " + layout.VersionString(),
		"slot: " + readTrim("/run/techo5/slot"),
		"uptime: " + uptime(),
		"go: " + runtime.Version(),
		"time zone: " + zoneSummary(),
	}
	if glass := screenType(); glass != "" {
		device = append(device, "screen type: "+glass)
	}
	section("device", strings.Join(device, "\n"))

	section("settings", settingsSummary(c))
	section("network", networkSection(ctx))
	// The log is where this device's own start script puts it, which is not the same file on all of
	// them, and not under StateDir on any; a panel's is in memory (daemonLog): an empty log section is
	// the one thing a bundle cannot be missing, since it is what somebody asked for the bundle to see.
	last, wakes := daemonLog(logTail, wakeTail)
	section("daemon log (last "+fmt.Sprint(logTail)+" lines)", last)
	section("wake words (last "+fmt.Sprint(wakeTail)+" detections and near misses)", wakes)
	if layout.BootLog != "" {
		section("boot log", tail(layout.BootLog, 120))
	}
	if fs := fsBundleSummary(); fs != "" {
		section("userdata filesystem", fs)
	}
	if fsLog := fsBundleLog(); fsLog != "" {
		section("userdata filesystem check log", fsLog)
	}
	if sec := secBundleSummary(ctx); sec != "" {
		section("security check", sec)
	}
	section("kernel crash records", crashList())
	section("kernel messages", tail("", 0))

	return r.Text(b.String())
}

// zoneSummary is the zone in force, where it came from, and whether the image has the zone database:
// a clock that is hours out is nearly always one of those three.
func zoneSummary() string {
	z := timezone.Get()
	zone, from := z.Current(), "from Home Assistant"
	if zone == "" {
		zone = "none set, so UTC"
	}
	if z.SetHere() {
		from = "set on the device"
	}
	db := "zone database present"
	if !timezone.HasDatabase() {
		db = "no zone database"
	}
	return fmt.Sprintf("%s (%s, %s; local time %s)", zone, from, db, time.Now().Format("15:04 MST"))
}

// settingsSummary is what the device is set to, without the settings that are secrets in themselves.
func settingsSummary(c config.Config) string {
	var out []string
	add := func(f string, v ...any) { out = append(out, fmt.Sprintf(f, v...)) }
	add("wake words: %d configured", len(c.Wake.Words))
	add("volume: %d", c.Speaker.Volume)
	add("speaker gain: %d dB", c.Speaker.GainDB)
	add("microphone muted: %t", c.Microphone.Muted || c.Microphone.MutedByButton)
	out = append(out, screenSettings(c)...)
	add("alarms: %d set, %d followed, sunrise=%d min", len(c.Alarms.List), len(c.Alarms.Follow), c.Alarms.SunriseMinutes)
	add("radio: source=%q own=%d favorites wired=%t", c.Home.RadioSource, len(c.Home.Radio.Own), c.Home.Radio.Configured())
	add("security: ssh=%t camera_web=%t screen_web=%t talk_back=%t takes=%t baby_monitor=%t settings_lock=%t", c.Security.SSH, c.Security.Camera, c.Security.Screen, c.Security.TalkBack, c.Security.Takes, c.Security.Baby, c.Security.LockPIN != "")
	add("switches: remote_api=%t camera_streaming=%t camera_discovery=%t camera_login_from_ha=%t nearest=%t noise_sensor=%t claps=%t clap_sense=%s clock_hold=%t",
		c.Remote.On, c.CamStream.On, c.CamStream.Discovery, c.CamStream.LoginFromHA, c.Nearest.Enabled(), c.Microphone.Noise, c.Microphone.Claps, c.Microphone.ClapSense.Label(), c.Screen.ClockHold)
	if c.Zigbee.On { // the Echo 4th gen's alone
		add("zigbee and thread radio: on, another address let in=%t", c.Zigbee.Address != "")
	}
	add("updates: channel=%q", c.Update.Channel)
	add("deck: set=%t pages=%d obs=%t obs_password=%t", c.Deck.Set(), len(c.Deck.Pages), c.Deck.OBS.Addr != "", c.Deck.OBS.Password != "")
	return strings.Join(out, "\n")
}

// networkSummary is the connection as the device sees it. The addresses in here are replaced like
// everything else; what is worth knowing is whether there is one at all.
func networkSummary(ctx context.Context) string {
	st := wifi.Current(ctx)
	var out []string
	out = append(out, fmt.Sprintf("wifi: connected=%t ssid=%q state=%q address=%q", st.Connected, st.SSID, st.State, st.Address))
	out = append(out, fmt.Sprintf("saved networks: %d", len(wifi.Saved())))
	return strings.Join(out, "\n")
}

// crashDir is where the Linux image's boot script (tools/linux/rootfs/etc/techo5/boot.sh) copies what
// pstore kept from the boot before. It is under /data/techo5-linux on every board, not StateDir: the
// bundle looked in StateDir/crash, which nothing writes, and said "(nothing)" on every device (#917).
var crashDir = "/data/techo5-linux/crash"

// crashMarkers are the lines a kernel prints when it dies or is about to, the first line of each
// report first: an oops prints "Unable to handle" or "Internal error" well before "Kernel panic".
// A WARNING's "PC is at" is left out: a warning the kernel carries on from is not why it restarted.
var crashMarkers = []string{
	"Unable to handle kernel", "Internal error:", "BUG: ", "hard LOCKUP", "soft lockup",
	"rcu_sched detected stall", "Kernel panic",
}

// crashExcerptBefore and crashExcerptAfter are how many lines around the first crash line of the
// newest record that has one go into the bundle: the call trace, and what led up to it.
const (
	crashExcerptBefore = 50
	crashExcerptAfter  = 40
)

// crashList is what the boot script kept from the kernel's own record of a crash, by name and size,
// and the lines around the crash in the newest record that holds one. The whole records are too
// big and too raw for a bundle, but the crash itself is what somebody whose device restarts by itself
// is asked for, and with SSH off the bundle is the only way to it. The redactor runs over it all.
func crashList() string {
	entries, err := os.ReadDir(crashDir)
	if err != nil {
		return ""
	}
	type record struct {
		name string
		line string
	}
	var recs []record
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			// Only the boot script's copies: a link or a device file left there is not read.
			continue
		}
		recs = append(recs, record{e.Name(), fmt.Sprintf("%s (%d bytes, %s)", e.Name(), info.Size(), info.ModTime().Format(time.RFC3339))})
	}
	if len(recs) == 0 {
		return ""
	}
	// Newest first: the boot script numbers its copies (00042-<boot id>-<record>), and copies from
	// before it did are named by a date and are older than any numbered one.
	numbered := func(n string) bool {
		return len(n) > 6 && n[5] == '-' && strings.Trim(n[:5], "0123456789") == ""
	}
	sort.Slice(recs, func(i, j int) bool {
		a, b := recs[i].name, recs[j].name
		if numbered(a) != numbered(b) {
			return numbered(a)
		}
		return a > b
	})
	lines := make([]string, len(recs))
	for i, r := range recs {
		lines[i] = r.line
	}
	out := strings.Join(lines, "\n") + "\n\nThese are in " + crashDir + " on the device, newest first."
	for _, r := range recs {
		if ex := crashExcerpt(filepath.Join(crashDir, r.name)); ex != "" {
			out += "\n\n--- the newest crash, from " + r.name + " ---\n" + ex
			break
		}
	}
	return out
}

// crashRead is the most of a record crashExcerpt reads: its end, where a crash is. A pstore record is
// tens of kilobytes; this is what a file in the folder that is not one costs the bundle at most.
const crashRead = 256 << 10

// crashExcerpt is the lines around the first crash line in a pstore record, or "" when it has none
// (a console record is kept after every warm restart, and most of them say nothing of a crash). Raw
// memory dumps are left out of it (memoryDump): they are no use without the kernel they came from, and
// a stack's words can hold whatever was passing through it.
func crashExcerpt(path string) string {
	b := readEnd(path, crashRead)
	if b == nil {
		return ""
	}
	var lines []string
	for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		if !memoryDump(l) {
			lines = append(lines, l)
		}
	}
	for _, m := range crashMarkers {
		for i, l := range lines {
			if strings.Contains(l, m) {
				from, to := max(0, i-crashExcerptBefore), min(len(lines), i+crashExcerptAfter+1)
				return strings.Join(lines[from:to], "\n")
			}
		}
	}
	return ""
}

// readEnd is the last n bytes of the regular file at path, from the first whole line in them; nil for
// anything else or a file it cannot read.
func readEnd(path string, n int64) []byte {
	// Only a regular file: not one a link points to, nor a FIFO that would block the open.
	if li, err := os.Lstat(path); err != nil || !li.Mode().IsRegular() {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	from := max(info.Size()-n, 0)
	b := make([]byte, info.Size()-from)
	got, err := f.ReadAt(b, from)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil
	}
	b = b[:got] // a file cut short since its size was read
	if from > 0 {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	return b
}

var (
	// kernelPrefix is what a kernel line starts with: a log level, its time, and on MediaTek's kernels
	// the core and the task.
	kernelPrefix = regexp.MustCompile(`^(?:<\d+>)?\[[^\]]*\]\s*(?:\(\d+\)\[[^\]]*\])?\s*`)
	// hexWord is a word of a memory dump: 4 to 16 hex digits, with the colon after an address.
	hexWord = regexp.MustCompile(`^(?:0x)?[0-9a-fA-F]{4,16}:?$`)
)

// memoryDump is whether a kernel line is a raw dump of memory: the "Stack: (0x... to 0x...)" and
// "Exception stack(...)" headers, and lines of mostly bare hex words ("ffffffc0: 00000000 ..." or the
// memory around each register an arm64 4.9 kernel prints). The call trace ("[<ffffff80...>] f+0x1c"),
// the registers ("x29: ffffffc0..."), "Code:", and the "Unable to handle", "PC is at" and "LR is at"
// lines are not.
func memoryDump(line string) bool {
	l := kernelPrefix.ReplaceAllString(line, "")
	if strings.HasPrefix(l, "Stack: (") || strings.HasPrefix(l, "Exception stack(") {
		return true
	}
	if strings.HasPrefix(l, "Code:") {
		return false
	}
	words := strings.Fields(l)
	if len(words) < 4 {
		return false
	}
	hex := 0
	for _, w := range words {
		if hexWord.MatchString(w) {
			hex++
		}
	}
	return hex*4 >= len(words)*3
}

// tail is the last n lines of a file. With no path it is the kernel's ring buffer instead.
func tail(path string, n int) string {
	var body []byte
	if path == "" {
		out, err := exec.Command("dmesg").Output()
		if err != nil {
			return ""
		}
		body, n = out, 80
	} else {
		b, err := os.ReadFile(path)
		if err != nil {
			return ""
		}
		body = b
	}
	lines := strings.Split(strings.TrimRight(string(body), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// readLog goes through the log at path once, line by line, so that a log grown large over weeks is
// never held whole: it keeps its last n lines, and its last wakeN wake word detections and near misses
// with their scores. Only the wake engine's own lines count, as it writes them - not a song title, an
// announcement or anything else in the log that happens to say the same words. The part moved aside when it
// got too long (path.1) is read before it: right after that, the log itself holds next to nothing.
func readLog(path string, n, wakeN int) (last, wakes string) {
	s := newLogScan(n, wakeN)
	for _, p := range []string{path + ".1", path} {
		s.file(p)
	}
	return s.lines.String(), s.found.String()
}

// file adds a file's lines, none when it cannot be read.
func (s logScan) file(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := r.ReadString('\n')
		if line != "" {
			s.add(strings.TrimRight(line, "\r\n"))
		}
		if err != nil {
			return
		}
	}
}

// logScan is the two rings a log is read into: the last n lines, and the last wakeN of the wake
// engine's.
type logScan struct{ lines, found *ring }

func newLogScan(n, wakeN int) logScan { return logScan{newRing(n), newRing(wakeN)} }

func (s logScan) add(line string) {
	s.lines.add(line)
	if wakeLine.MatchString(line) {
		s.found.add(line)
	}
}

// wakeLine is one of the wake engine's own lines: the message comes straight after the level and the
// time, where nothing from outside the daemon can be put, and the slot is its first field.
var wakeLine = regexp.MustCompile(`^[A-Z] \[ *[0-9.]+\] wake (detected|near miss) slot=`)

// ring keeps the last lines added to it, as many as it was made for.
type ring struct {
	lines []string
	next  int
	full  bool
}

func newRing(n int) *ring { return &ring{lines: make([]string, max(n, 0))} }

func (r *ring) add(line string) {
	if len(r.lines) == 0 {
		return
	}
	r.lines[r.next] = line
	r.next = (r.next + 1) % len(r.lines)
	r.full = r.full || r.next == 0
}

// String is the lines kept, oldest first, one to a line.
func (r *ring) String() string {
	if !r.full {
		return strings.Join(r.lines[:r.next], "\n")
	}
	return strings.Join(append(append([]string(nil), r.lines[r.next:]...), r.lines[:r.next]...), "\n")
}

func readTrim(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "?"
	}
	return strings.TrimSpace(string(b))
}

func uptime() string {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return "?"
	}
	var secs float64
	if _, err := fmt.Sscanf(string(b), "%f", &secs); err != nil {
		return "?"
	}
	return (time.Duration(secs) * time.Second).Round(time.Minute).String()
}

// serial is this unit's, for the redactor to take out wherever it appears.
func serial() string {
	for _, p := range []string{"/proc/idme/serial", filepath.Join(layout.StateDir, "serial")} {
		if s := readTrim(p); s != "" && s != "?" {
			return s
		}
	}
	return ""
}

// phonePlaying is the name of the phone playing over Bluetooth, from the name of what is being
// received: not AirPlay's, Spotify's or the like, which are the apps' names and would be replaced
// wherever the bundle says them.
func phonePlaying(receiving string) (string, bool) {
	return strings.CutPrefix(receiving, media.BluetoothPrefix)
}

// snapcastHost is the host of a Snapcast server setting, with any port taken off.
func snapcastHost(server string) string {
	server = strings.TrimSpace(server)
	if host, _, err := net.SplitHostPort(server); err == nil {
		return host
	}
	return server
}

// screenType is which of its board's screens this unit has, as the bootloader names it on the kernel's
// command line (lcm=, and the id it read from the panel): the first thing to know when a picture is wrong
// on some units only (#1327). Empty where none is named,
// as on a Dot.
func screenType() string {
	b, _ := os.ReadFile("/proc/cmdline")
	return screenTypeOf(string(b))
}

func screenTypeOf(cmdline string) string {
	name, id := "", ""
	for _, w := range strings.Fields(cmdline) {
		if v, ok := strings.CutPrefix(w, "lcm="); ok {
			name = v
		}
		if v, ok := strings.CutPrefix(w, "nt35521_id="); ok {
			id = " (id " + v + ")"
		}
	}
	if name == "" {
		return ""
	}
	return name + id
}
