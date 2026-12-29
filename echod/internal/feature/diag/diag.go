// Package diag is what the device says about itself: its temperature, its cores, its disk, its link,
// and where on the network it is. Nothing here changes what it does.
package diag

import (
	"context"
	"log/slog"
	"math"
	"net"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/android/firewall"
	"github.com/HuskerMinion/techo5/echod/internal/android/setup"
	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/bluetooth"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/cpuboost"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/bootreason"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/lib/tlsskip"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

func init() {
	// Before anything is built, so that no request has yet gone out over the transport being
	// replaced and nothing is reading the variable as it is written.
	http.DefaultTransport = transport

	component.Register(component.Network, Get(), component.Order(90))
}

// The radio's thermal zone, by the name the kernel gives it; the CPU's goes by several names and
// metrics.CPUTemperature picks it out.
const (
	radioZone = "mtktswmt"
)

// adbPort is where adbd listens: the boot image sets service.adb.tcp.port, and this is that port.
const adbPort = 5555

type Diag struct {
	testPlayback *esphome.Button

	cached *esphome.Sensor
	free   *esphome.Sensor
	purge  *esphome.Button
	// flash is the eMMC's own report of its wear and what has been written to it since boot.
	flash *flash
	// fs is userdata's ext4 error count and next-boot check button, where /data is ext4.
	fs *fsHealth
	// sec is the read-only kernel hardening and eMMC self-check verdict on Linux images.
	sec *secCheck
	// house is whether a house word is set, and nothing more about it.
	house *houseWord

	// restart is the daemon restarting on request: the way out of a state nothing else clears, without
	// pulling the plug.
	restart *esphome.Button

	temperature  *esphome.Sensor
	radioTemp    *esphome.Sensor
	boardTemp    *boardTemp
	lidarSensors *lidarSensors
	cores        *esphome.Sensor
	coresOnline  *esphome.Sensor
	load         *esphome.Sensor
	// bootReason is why the device last started (lib/bootreason), there only on an image whose boot
	// works it out.
	bootReason *esphome.TextSensor
	// cpu is CPU usage: the share of the online cores' time spent busy since the last reading, which
	// cpuBusy and cpuTotal hold. The load average counts threads asleep in the vendor drivers and
	// reads 3 to 8 on an idle speaker; this is what says how hard the processor is working.
	cpu               *esphome.Sensor
	cpuBusy, cpuTotal uint64
	memory            *esphome.Sensor
	booted            *esphome.TextSensor
	lux               *esphome.Sensor
	lensCover         *esphome.BinarySensor
	bootImage         *esphome.BinarySensor // nil where there is nothing to report (bootimage_dot.go)
	roomLevel         *esphome.Sensor
	roomFloor         *esphome.Sensor

	luxPath string

	adb   *esphome.Switch
	tls   *esphome.Switch
	ip    *esphome.TextSensor
	color *esphome.TextSensor

	signal *esphome.Sensor
	rxRate *esphome.Sensor
	txRate *esphome.Sensor
	ads    *esphome.Sensor

	interval *esphome.Number
	minCores *esphome.Number

	// touchBoost is the Touch boost switch (hardware/cpuboost), where this device has one.
	touchBoost *esphome.Switch
	// fastCores is Touch boost: fast cores, which matters only while the boost itself is on.
	fastCores *esphome.Switch

	// wake restarts the collector's wait when the interval changes, so a shorter one takes effect now
	// rather than after the wait already running. Buffered: a change while nothing is waiting is not
	// worth blocking on.
	wake chan struct{}

	last struct {
		at       time.Time
		rx, tx   float64
		reports  uint64
		recorded bool
	}
}

var (
	once   sync.Once
	shared *Diag
)

func Get() *Diag {
	once.Do(func() {
		shared = &Diag{wake: make(chan struct{}, 1), house: newHouseWord()}
		shared.storage()
		shared.hardware()
		shared.radio()
		shared.remote()
		shared.playback()
		shared.identity()
		shared.collector()

		component.Subscribed.Listen(func(struct{}) { shared.soon() })
	})
	return shared
}

// readableOnAndroid is which of the kernel-read sensors a tablet lets the app read now.
func (d *Diag) readableOnAndroid(r metrics.Reader) []esphome.Entity {
	temps := r.Temperatures()
	one, _ := r.Load()
	signal, rx, tx := r.Wifi()
	return pickReadable(d, sensorReadings{
		temp: metrics.CPUTemperature(temps), load: one, signal: signal, rx: rx, tx: tx,
		radio: reading(temps, radioZone), lux: roomLux(r, d.luxPath),
	}, radioHere(), luxHere())
}

// sensorReadings is one look at the sensors a tablet may keep from an app.
type sensorReadings struct {
	temp, load, signal, rx, tx, radio, lux metrics.Reading
}

// pickReadable is the sensors with a reading; Wi-Fi traffic goes as a pair, since a rate needs both.
func pickReadable(d *Diag, s sensorReadings, radio, lux bool) []esphome.Entity {
	var out []esphome.Entity
	if s.temp.Known {
		out = append(out, d.temperature)
	}
	if s.load.Known {
		out = append(out, d.load)
	}
	if s.signal.Known {
		out = append(out, d.signal)
	}
	if s.rx.Known && s.tx.Known {
		out = append(out, d.rxRate, d.txRate)
	}
	if radio && s.radio.Known {
		out = append(out, d.radioTemp)
	}
	if lux && s.lux.Known {
		out = append(out, d.lux)
	}
	return out
}

func (d *Diag) Name() string { return "diagnostics" }

func (d *Diag) Entities() []esphome.Entity {
	out := []esphome.Entity{
		d.cached, d.free, d.purge, d.restart,
		d.cores, d.coresOnline, d.memory, d.booted,
		d.roomLevel, d.roomFloor,
		d.tls, d.ip, d.color,
		d.testPlayback, d.interval,
	}
	// An app on a tablet may not read the kernel's temperatures, load, Wi-Fi link or light sensor
	// (techo5-panel#16): there each is offered only if it can be read now, since one that could never have
	// a value is only an "unavailable" row in Home Assistant. Elsewhere every one is offered without
	// reading anything (the Wi-Fi reading can wait seconds for iw), and a board without one shows unknown.
	if runtime.GOOS == "android" { // the Panel app only, not an Echo's daemon run under Fire OS
		out = append(out, d.readableOnAndroid(metrics.Reader{})...)
	} else {
		out = append(out, d.temperature, d.load, d.signal, d.rxRate, d.txRate)
		if radioHere() {
			out = append(out, d.radioTemp)
		}
		if luxHere() {
			out = append(out, d.lux)
		}
	}
	out = append(out, d.boardTemp.entities()...)
	out = append(out, d.lidarSensors.entities()...)
	if _, ok := bootreason.Last(); ok {
		out = append(out, d.bootReason)
	}
	if d.bootImage != nil {
		out = append(out, d.bootImage)
	}
	out = append(out, d.flash.entities()...)
	out = append(out, d.fs.entities()...)
	out = append(out, d.sec.entities()...)
	out = append(out, d.house.sensor)
	// An app on a tablet may not read /proc/stat; a sensor that could never have a value is left out.
	if _, _, ok := (metrics.Reader{}).CPUTime(); ok {
		out = append(out, d.cpu)
	}
	// Holding cores online is the hotplug governor's, which an app on a tablet may not touch (coresHere).
	if coresHere {
		out = append(out, d.minCores)
	}
	// What the BLE radio hears, where the daemon has the radio (bluetooth.Here).
	if bluetooth.Here {
		out = append(out, d.ads)
	}
	if d.touchBoost != nil {
		out = append(out, d.touchBoost, d.fastCores)
	}
	// adbd is Android's. On the Linux image there is none to reach, and the saved setting is read by
	// the Android daemon the unit falls back to, where it would open root adb to the network. A panel
	// has no firewall of its own to open it in (adbHere).
	if layout.OnAndroid() && adbHere {
		out = append(out, d.adb)
	}
	if d.lensCover != nil {
		out = append(out, d.lensCover)
	}
	return out
}

// collector builds the one setting these readings have: how often to take them.
func (d *Diag) collector() {
	d.interval = &esphome.Number{
		Base: esphome.Base{
			ObjectID: "metrics_interval",
			Name:     "Metrics interval",
			Icon:     "mdi:timer-sync",
			Category: esphome.CategoryConfig,
		},
		Min: 10, Max: 3600, Step: 10, Unit: "s",
		Mode: esphome.NumberBox,
	}

	d.interval.OnCommand = func(v float32) {
		d.interval.Set(v)
		if err := config.Set().Diag().Interval(int(v)); err != nil {
			slog.Error("saving the metrics interval failed", "err", err)
		}

		// The wait already running was measured against the old interval.
		d.soon()
	}

	d.minCores = &esphome.Number{
		Base: esphome.Base{
			ObjectID: "min_cores",
			Name:     "Minimum CPU cores",
			Icon:     "mdi:cpu-64-bit",
			Category: esphome.CategoryConfig,
		},
		Min: 1, Max: float64(setup.Present()), Step: 1,
		Mode: esphome.NumberBox,
	}

	// The clocks and cores held up while the screen is touched are the 2nd gen Show 8's own (cpuboost).
	if layout.AthenaMainline() {
		d.touchBoost = &esphome.Switch{
			Base: esphome.Base{
				ObjectID: "touch_boost",
				Name:     "Touch boost",
				Icon:     "mdi:gesture-swipe",
				Category: esphome.CategoryConfig,
			},
		}
		d.touchBoost.OnCommand = func(on bool) {
			cpuboost.SetEnabled(on)
			d.touchBoost.Set(on)
			if err := config.Set().Diag().TouchBoostOff(!on); err != nil {
				slog.Error("saving a setting failed", "setting", d.touchBoost.ObjectID, "err", err)
			}
		}
		d.fastCores = &esphome.Switch{
			Base: esphome.Base{
				ObjectID: "touch_boost_fast_cores",
				Name:     "Touch boost: fast cores (experimental)",
				Icon:     "mdi:speedometer",
				Category: esphome.CategoryConfig,
			},
		}
		d.fastCores.OnCommand = func(on bool) {
			cpuboost.SetFastCores(on)
			d.fastCores.Set(on)
			if err := config.Set().Diag().TouchBoostSlowCores(!on); err != nil {
				slog.Error("saving a setting failed", "setting", d.fastCores.ObjectID, "err", err)
			}
		}
	}

	d.minCores.OnCommand = func(v float32) {
		if err := setup.MinCores(int(v)); err != nil {
			slog.Error("holding cores online failed", "cores", int(v), "err", err)
			return
		}
		d.minCores.Set(v)
		if err := config.Set().Diag().MinCores(int(v)); err != nil {
			slog.Error("saving a setting failed", "setting", d.minCores.ObjectID, "err", err)
		}
		d.soon()
	}
}

// soon asks the collector to sample without waiting out the rest of its interval.
func (d *Diag) soon() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// Run collects the readings that drift, once at the start and then on the interval.
//
// Immediately, not after the first wait: the readings go into entities that hold their last value
// until Home Assistant asks, so a device that waited would report nothing at all until then — and a
// restart is exactly when somebody is looking.
func (d *Diag) Run(ctx context.Context) error {
	safe.Go("lux as it changes", func() { d.followLux(ctx) })
	d.boardTemp.start(ctx)
	d.lidarSensors.start(ctx)
	for {
		d.Sample()

		t := time.NewTimer(time.Duration(config.Get().Diag.Interval) * time.Second)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil
		case <-d.wake:
			t.Stop()
		case <-t.C:
		}
	}
}

// playback is a known signal through the reply path with nothing in front of it. A reply is 16 kHz
// audio fetched over HTTP and stretched here, so judging a resampling by ear against a reply
// confounds the filter with the network and with whatever the pipeline said.
func (d *Diag) playback() {
	spk := speaker.Get()

	d.testPlayback = &esphome.Button{
		Base: esphome.Base{
			ObjectID: "test_playback",
			Name:     "Test playback",
			Icon:     "mdi:waveform",
			Category: esphome.CategoryDiagnostic,
		},
		OnPress: func() {
			slog.Info("test playback", "resampling", spk.Resampling(), "step", spk.Step())
			spk.PlayVoice(speaker.VoiceSweep())
		},
	}
}

// remote opens the port adbd listens on, for getting at a device that is not on a cable.
func (d *Diag) remote() {
	d.adb = &esphome.Switch{
		Base: esphome.Base{
			ObjectID: "remote_adb",
			Name:     "Remote adb",
			Icon:     "mdi:bug-outline",
			Category: esphome.CategoryDiagnostic,
		},
	}

	d.adb.OnCommand = func(on bool) {
		if err := d.reachable(on); err != nil {
			d.adb.Set(!on)
			return
		}
		if err := config.Set().Diag().RemoteADB(on); err != nil {
			slog.Error("saving a setting failed", "setting", d.adb.ObjectID, "err", err)
		}
	}

	d.tls = &esphome.Switch{
		Base: esphome.Base{
			ObjectID: "insecure_tls",
			Name:     "Skip certificate checks",
			Icon:     "mdi:lock-off-outline",
			Category: esphome.CategoryDiagnostic,
		},
	}

	d.tls.OnCommand = func(on bool) {
		insecureTLS(on)
		d.tls.Set(on)
		if err := config.Set().Diag().InsecureTLS(on); err != nil {
			slog.Error("saving a setting failed", "setting", d.tls.ObjectID, "err", err)
		}
	}

	// The protocol's device info carries the mac and no address, so this is the only place Home
	// Assistant can learn where the device actually is.
	d.ip = &esphome.TextSensor{
		Base: esphome.Base{
			ObjectID: "ip_address",
			Name:     "IP address",
			Icon:     "mdi:ip-network",
			Category: esphome.CategoryDiagnostic,
		},
	}
	d.address()
}

// Everything the device downloads through the default transport — wake word models, the audio Home
// Assistant serves, the pictures a slideshow shows — follows the diagnostics switch "Skip
// certificate checks" through tlsskip, alongside the clients that wrap their own transports with it.
//
// What is installed here is a tlsskip switch around Go's default transport: one transport that
// checks certificates and a clone that does not, neither changed after it is built. Turning the
// switch back off closes idle connections on every skipping transport: a connection already in use
// finishes its stream and is not reused afterward.
//
// The updater is not part of this either way: it keeps its own client, because an update installs as
// root and must be believed only when the release key signed it (update/trust.go).

// transport is the default transport from here on. Nothing may assert http.DefaultTransport to
// *http.Transport any more; it is this.
var transport = wrapDefaultTransport()

func wrapDefaultTransport() http.RoundTripper {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		// Nothing has replaced it in any build of this daemon; a transport of our own rather than a
		// panic if something ever does.
		base = &http.Transport{Proxy: http.ProxyFromEnvironment}
	}
	return tlsskip.Wrap(base)
}

// insecureTLS moves the switch. Called from the entity's command and from Restore.
func insecureTLS(on bool) {
	tlsskip.Set(on)
	if on {
		slog.Warn("certificates are not being checked")
	}
}

// reachable opens or closes the adb port and moves the switch to match what the chain now says.
func (d *Diag) reachable(on bool) error {
	change, what := func() error { return firewall.Close(firewall.ADB) }, "closing"
	if on {
		change, what = func() error { return firewall.Open(firewall.ADB, adbPort) }, "opening"
	}

	if err := change(); err != nil {
		slog.Error(what+" the adb port failed", "port", adbPort, "err", err)
		return err
	}

	slog.Warn("remote adb", "open", on, "port", adbPort)
	d.adb.Set(on)
	return nil
}

func (d *Diag) address() {
	d.ip.Set(addressList(metrics.Addresses()))
}

// addressList is the addresses for the IP address sensor, the IPv4 ones first: Home Assistant keeps
// only a state's first 255 characters, and two or three IPv6 addresses filled them before a VPN's
// address got in.
func addressList(addrs []net.IP) string {
	var v4, v6 []string
	for _, ip := range addrs {
		if ip.To4() != nil {
			v4 = append(v4, ip.String())
		} else {
			v6 = append(v6, ip.String())
		}
	}
	return strings.Join(append(v4, v6...), ", ")
}

// identity is what the device is rather than what it is doing. The shell color comes off the factory
// idme partition, which never changes, so it is read once here rather than sampled.
func (d *Diag) identity() {
	d.color = &esphome.TextSensor{
		Base: esphome.Base{
			ObjectID: "hardware_color",
			Name:     "Hardware color",
			Icon:     "mdi:palette",
			Category: esphome.CategoryDiagnostic,
		},
	}
	d.color.Set(layout.Color(layout.Idme("productid2"), layout.Idme("serial")))
}

// storage builds what the device says about its own disk. Cached is what could be deleted without
// losing anything: wake word models no slot is listening for, which Home Assistant still offers and
// will serve again on the next selection. Nothing else is cache yet.
//
// Reported in kilobytes because the protocol carries a state as a float32, which counts bytes exactly
// only to sixteen megabytes. Home Assistant converts for display, so a size class in kB can still be
// read in MB.
func (d *Diag) storage() {
	d.cached = &esphome.Sensor{
		Base: esphome.Base{
			ObjectID: "cached_data",
			Name:     "Cached data",
			Icon:     "mdi:cached",
			Category: esphome.CategoryDiagnostic,
		},
		Unit:        "kB",
		DeviceClass: "data_size",
		StateClass:  esphome.StateClassMeasurement,
	}
	d.free = &esphome.Sensor{
		Base: esphome.Base{
			ObjectID: "free_space",
			Name:     "Free space",
			Icon:     "mdi:harddisk",
			Category: esphome.CategoryDiagnostic,
		},
		Unit:        "kB",
		DeviceClass: "data_size",
		StateClass:  esphome.StateClassMeasurement,
	}

	d.purge = &esphome.Button{
		Base: esphome.Base{
			ObjectID: "purge_cache",
			Name:     "Purge cache",
			Icon:     "mdi:delete-sweep",
			Category: esphome.CategoryDiagnostic,
		},
		OnPress: func() {
			gone, freed := wake.Lib().Purge(inUse())
			slog.Info("cache purged", "models", gone, "bytes", freed)
			d.Measure()
		},
	}

	// A restart through the supervisor, the way an update's restart goes: the ring and the speaker are
	// put down properly, and an update still on trial is not rolled back as a reboot would.
	d.restart = &esphome.Button{
		Base: esphome.Base{
			ObjectID: "restart",
			Name:     "Restart",
			Category: esphome.CategoryConfig,
		},
		DeviceClass: "restart",
		OnPress: func() {
			slog.Warn("restarting: asked to from Home Assistant")
			update.Restart("restart button")
		},
	}

	d.flash = newFlash(metrics.Reader{})
	d.fs = newFSHealth()
	d.sec = newSecCheck()
}

// radio builds what the wireless side reports: the link, what it carries, and what the Bluetooth
// proxy hears. They share one antenna, so these belong together — scanning is paid for in throughput.
func (d *Diag) radio() {
	d.signal = &esphome.Sensor{
		Base: esphome.Base{
			ObjectID: "wifi_signal", Name: "Wifi signal", Icon: "mdi:wifi",
			Category: esphome.CategoryDiagnostic,
		},
		Unit:        "dBm",
		DeviceClass: "signal_strength",
		StateClass:  esphome.StateClassMeasurement,
	}

	rate := func(id, name, icon string) *esphome.Sensor {
		return &esphome.Sensor{
			Base: esphome.Base{
				ObjectID: id, Name: name, Icon: icon, Category: esphome.CategoryDiagnostic,
			},
			Unit:       "kB/s",
			StateClass: esphome.StateClassMeasurement,
			Decimals:   1,
		}
	}
	d.rxRate = rate("wifi_received", "Wifi received", "mdi:download-network")
	d.txRate = rate("wifi_sent", "Wifi sent", "mdi:upload-network")

	d.ads = &esphome.Sensor{
		Base: esphome.Base{
			ObjectID: "ble_advertisements", Name: "BLE advertisements", Icon: "mdi:bluetooth-audio",
			Category: esphome.CategoryDiagnostic,
		},
		Unit:       "/s",
		StateClass: esphome.StateClassMeasurement,
		Decimals:   1,
	}
}

// hardware builds what the board says about itself. Two temperatures on most boards: the CPU
// answers "is it working hard" and the combo chip answers "is it the radio". The Echo Dot 5th gen
// and the Echo 4th gen also have a board temperature (boardtemp.go).
//
// Cores are reported twice on purpose. This kernel hotplugs them, so a device with four can be running
// two, and echod's share of a CPU means something different depending on which number you hold it
// against.
func (d *Diag) hardware() {
	temp := func(id, name, icon string) *esphome.Sensor {
		return &esphome.Sensor{
			Base: esphome.Base{
				ObjectID: id, Name: name, Icon: icon, Category: esphome.CategoryDiagnostic,
			},
			Unit:        "°C",
			DeviceClass: "temperature",
			StateClass:  esphome.StateClassMeasurement,
			Decimals:    1,
		}
	}
	d.temperature = temp("cpu_temperature", "CPU temperature", "mdi:thermometer")
	d.radioTemp = temp("radio_temperature", "Radio temperature", "mdi:thermometer")
	d.boardTemp = newBoardTemp(metrics.Reader{})
	d.lidarSensors = newLidarSensors(metrics.Reader{})

	count := func(id, name string) *esphome.Sensor {
		return &esphome.Sensor{
			Base: esphome.Base{
				ObjectID: id, Name: name, Icon: "mdi:cpu-64-bit", Category: esphome.CategoryDiagnostic,
			},
			StateClass: esphome.StateClassMeasurement,
		}
	}
	d.cores = count("cpu_cores", "CPU cores")
	d.coresOnline = count("cpu_cores_online", "CPU cores online")

	// Sampled with everything else, so at the default interval this shows the room's resting level rather
	// than tracking speech. That is the number worth having: the sensitivity is set as a distance above
	// the floor, and both sides of it are here. The floor is the room's own, which on a quiet Dot, Echo 2
	// or Spot is well under the least the level counts from (mic.Source.Floor, #377).
	room := func(id, name, icon string) *esphome.Sensor {
		return &esphome.Sensor{
			Base: esphome.Base{
				ObjectID: id, Name: name, Icon: icon,
				DeviceID: component.DeviceMicrophone,
				Category: esphome.CategoryDiagnostic,
			},
			StateClass: esphome.StateClassMeasurement,
			Decimals:   2,
		}
	}
	d.roomLevel = room("room_level", "Room level", "mdi:waveform")
	d.roomFloor = room("room_floor", "Room floor", "mdi:arrow-collapse-down")

	d.load = &esphome.Sensor{
		Base: esphome.Base{
			ObjectID: "load_average", Name: "Load average", Icon: "mdi:gauge",
			Category: esphome.CategoryDiagnostic,
		},
		StateClass: esphome.StateClassMeasurement,
		Decimals:   2,
	}
	d.cpu = &esphome.Sensor{
		Base: esphome.Base{
			ObjectID: "cpu_usage", Name: "CPU usage", Icon: "mdi:cpu-64-bit",
			Category: esphome.CategoryDiagnostic,
		},
		Unit:       "%",
		StateClass: esphome.StateClassMeasurement,
	}
	d.memory = &esphome.Sensor{
		Base: esphome.Base{
			ObjectID: "memory_available", Name: "Memory available", Icon: "mdi:memory",
			Category: esphome.CategoryDiagnostic,
		},
		Unit:        "kB",
		DeviceClass: "data_size",
		StateClass:  esphome.StateClassMeasurement,
	}

	// When the device started, as a time rather than a count of seconds: Home Assistant shows a
	// timestamp as "3 hours ago" and keeps that current itself, where an uptime in seconds would be a
	// new state on every sample and fill the recorder with them. A text sensor because a sensor's
	// state is a float32, which holds a date only to the nearest two minutes.
	d.bootReason = &esphome.TextSensor{
		Base: esphome.Base{
			ObjectID: "last_boot_reason", Name: "Last boot reason", Icon: "mdi:restart-alert",
			Category: esphome.CategoryDiagnostic,
		},
	}
	if r, ok := bootreason.Last(); ok {
		d.bootReason.Set(r)
		slog.Info("last boot", "reason", r)
	}
	d.booted = &esphome.TextSensor{
		Base: esphome.Base{
			ObjectID: "last_boot", Name: "Last boot", Icon: "mdi:restart",
			Category: esphome.CategoryDiagnostic,
		},
		DeviceClass: "timestamp",
	}

	// A Dot whose boot image leaves a window where a boot cut short ends in Fire OS: Home Assistant
	// shows it as an update to install, which tools/update-boot.py does (bootimage_dot.go). Only where
	// the boot image's first breadcrumb could be read, and read once: it is this boot's.
	if known, old := bootImageOld(); known {
		d.bootImage = &esphome.BinarySensor{
			Base: esphome.Base{
				ObjectID: "boot_image_update", Name: "Boot image update", Icon: "mdi:chip",
				Category: esphome.CategoryDiagnostic,
			},
			DeviceClass: "update",
		}
		d.bootImage.Set(old)
		if old {
			slog.Warn("boot image: out of date; a boot cut short can leave the next power-on in Fire OS. tools/update-boot.py updates it")
		}
	}

	// Where the room's brightness is read from. A file under iio or an als_lux is preferred when the
	// board has one; the Shows and the Spot do not, and report through the input device the screen's
	// auto-brightness already reads, which roomLux takes instead. So an empty path here is the normal
	// case on most of these devices and says nothing about whether there is a sensor — it used to be
	// logged as "no light sensor found", which was alarming and wrong on every board that has one.
	d.luxPath = metrics.Reader{}.LuxPath()
	if d.luxPath == "" {
		slog.Info("room brightness comes from the light sensor service; no lux file on this board")
	} else {
		slog.Info("room brightness", "at", d.luxPath)
	}
	d.lux = &esphome.Sensor{
		Base: esphome.Base{
			ObjectID: "lux", Name: "Lux", Icon: "mdi:brightness-6",
			Category: esphome.CategoryDiagnostic,
		},
		Unit:        "lx",
		DeviceClass: "illuminance",
		StateClass:  esphome.StateClassMeasurement,
	}

}

// Start builds the one entity that cannot be built with the others.
//
// Everything above is made in Get, which init calls, so it is all in place before anything starts.
// The lens cover cannot be: its package does not know whether there is a shutter until it has opened
// the input device, and that happens in the hardware phase, long after this package's init has run.
// Asking at init got false on every device including the Show 8, so the sensor was never published
// anywhere — the camera still refused a closed shutter, because that is read when the camera opens,
// but Home Assistant was never told the cover existed.
//
// This runs in the network phase at order 90, after the hardware phase and before the api service at
// order 99 collects the entity list.
func (d *Diag) Start(context.Context) error {
	// Start runs again on every restart; the entity is made once, because the list has been handed
	// out by then and a fresh one would not be in it.
	if d.lensCover != nil {
		return nil
	}
	// The camera's physical shutter, on the one device that has one. A cover that cannot be seen is
	// not reported at all: an entity that always says "open" would look like an assurance and be none.
	present, covered := lensCover()
	if !present {
		return nil
	}
	d.lensCover = &esphome.BinarySensor{
		Base: esphome.Base{
			ObjectID: "lens_cover", Name: "Lens cover", Icon: "mdi:camera-off",
			Category: esphome.CategoryDiagnostic,
		},
		DeviceClass: "opening",
	}
	// Closed is the safe state, so the sensor reads the way a door does: open means uncovered.
	d.lensCover.Set(!covered)
	watchLensCover(func(covered bool) { d.lensCover.Set(!covered) })
	return nil
}

// Measure republishes what the disk holds. Called at start-up and after anything that adds to the cache
// or takes from it, so the number is right the moment a purge finishes rather than a minute later.
func (d *Diag) Measure() {
	_, cached := wake.Cached(wake.Lib().Dir(), inUse())
	d.cached.Set(float32(cached / 1024))

	free, err := metrics.Free(layout.StateDir)
	if err != nil {
		slog.Error("reading free space failed", "dir", layout.StateDir, "err", err)
		return
	}
	d.free.Set(float32(free / 1024))
}

// Restore is the disk as it stands at start-up, which the slots decide: a model no slot wants is
// cache. It runs with the rest so the numbers are there before Home Assistant asks.
func (d *Diag) Restore(c config.Config) {
	d.Measure()
	d.house.follow(c.Home.HouseWord, true)

	d.interval.Set(float32(c.Diag.Interval))
	slog.Info("restored", "what", d.interval.ObjectID, "using", c.Diag.Interval)

	// The chain is empty after a reboot but not after an echod restart, so the rule is put back or
	// taken away rather than either being assumed.
	if !layout.OnAndroid() || !adbHere {
		// Off the Linux image the switch is not offered; one saved on before is cleared, so the Fire OS
		// fallback does not open adb to the network from this file. Nor on a panel.
		if c.Diag.RemoteADB {
			if err := config.Set().Diag().RemoteADB(false); err != nil {
				slog.Error("clearing remote adb failed", "err", err)
			} else {
				slog.Warn("remote adb was saved on; cleared, since this device does not offer it")
			}
		}
	} else if err := d.reachable(c.Diag.RemoteADB); err == nil {
		slog.Info("restored", "what", d.adb.ObjectID, "using", c.Diag.RemoteADB)
	}

	insecureTLS(c.Diag.InsecureTLS)
	d.tls.Set(c.Diag.InsecureTLS)
	slog.Info("restored", "what", d.tls.ObjectID, "using", c.Diag.InsecureTLS)

	if d.touchBoost != nil {
		cpuboost.SetEnabled(!c.Diag.TouchBoostOff)
		d.touchBoost.Set(!c.Diag.TouchBoostOff)
		slog.Info("restored", "what", d.touchBoost.ObjectID, "using", !c.Diag.TouchBoostOff)
		cpuboost.SetFastCores(!c.Diag.TouchBoostSlowCores)
		d.fastCores.Set(!c.Diag.TouchBoostSlowCores)
		slog.Info("restored", "what", d.fastCores.ObjectID, "using", !c.Diag.TouchBoostSlowCores)
	}

	if !coresHere {
		return
	}
	if err := setup.MinCores(c.Diag.MinCores); err != nil {
		slog.Error("holding cores online failed", "cores", c.Diag.MinCores, "err", err)
	} else {
		d.minCores.Set(float32(c.Diag.MinCores))
		slog.Info("restored", "what", d.minCores.ObjectID, "using", c.Diag.MinCores)
	}
}

// Sample takes every reading at once, so they come from the same moment and line up when something
// is wrong.
func (d *Diag) Sample() {
	d.Measure()
	d.board()
	d.address()
	d.wireless()
	d.room()
	d.flash.sample(time.Now())
	d.fs.sample()
	d.sec.sampleAsync(time.Now())
	d.house.follow(config.Get().Home.HouseWord, false)
}

// room is what the level the ring can react to is reading, and the room's floor under it.
func (d *Diag) room() {
	source := mic.Get()
	d.roomLevel.Set(float32(source.Peak()))
	d.roomFloor.Set(float32(source.Floor()))
}

// wireless publishes the link and the two things competing for it. Rates come from what changed since
// the last beat, so the first one after a start reports nothing rather than counting from boot.
func (d *Diag) wireless() {
	signal, rx, tx := metrics.Reader{}.Wifi()
	set(d.signal, signal)

	reports := bluetooth.Get().Reports()

	now := time.Now()
	was := d.last
	d.last.at, d.last.rx, d.last.tx, d.last.reports, d.last.recorded = now, rx.Value, tx.Value, reports, true

	if !was.recorded {
		return
	}
	secs := now.Sub(was.at).Seconds()
	if secs <= 0 {
		return
	}

	if rx.Known {
		d.rxRate.Set(float32((rx.Value - was.rx) / secs / 1024))
	}
	if tx.Known {
		d.txRate.Set(float32((tx.Value - was.tx) / secs / 1024))
	}
	d.ads.Set(float32(float64(reports-was.reports) / secs))
}

// board reads the hardware and publishes what it reported. A sensor with no reading is left alone
// rather than set to zero: a board without that sensor should show unknown, not a plausible lie.
func (d *Diag) board() {
	r := metrics.Reader{}

	temps := r.Temperatures()
	set(d.temperature, metrics.CPUTemperature(temps))
	set(d.radioTemp, reading(temps, radioZone))

	present, online := r.Cores()
	set(d.cores, present)
	set(d.coresOnline, online)

	one, _ := r.Load()
	set(d.load, one)
	d.cpuUsage(r)

	available, _ := r.Memory()
	set(d.memory, available)

	d.boot(r)

	set(d.lux, roomLux(r, d.luxPath))
	d.lidarSensors.sample()
}

// cpuUsage publishes how busy the cores were since the last reading. The first reading only sets the
// mark.
func (d *Diag) cpuUsage(r metrics.Reader) {
	busy, total, ok := r.CPUTime()
	if !ok {
		return
	}
	if d.cpuTotal > 0 && total > d.cpuTotal && busy >= d.cpuBusy {
		d.cpu.Set(float32(math.Round(100 * float64(busy-d.cpuBusy) / float64(total-d.cpuTotal))))
	}
	d.cpuBusy, d.cpuTotal = busy, total
}

// boot publishes when the device started. Not before the clock is set: until NTP has run the kernel
// works the boot time out from an RTC that can be years out, and Home Assistant would show that. The
// kernel's figure moves by a second now and then as the clock is disciplined, which is not worth a
// new state, so it is published when it has moved by more than a minute.
func (d *Diag) boot(r metrics.Reader) {
	at, ok := r.BootTime()
	if !ok || !clockSet(time.Now()) {
		return
	}
	if was, err := time.Parse(time.RFC3339, d.booted.Get()); err == nil && absDuration(at.Sub(was)) <= time.Minute {
		return
	}
	d.booted.Set(at.UTC().Format(time.RFC3339))
}

// clockSet reports whether the wall clock can be believed; alarm keeps the same test.
func clockSet(now time.Time) bool { return now.Year() >= 2025 }

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

// reading picks one thermal zone out of what was found.
func reading(temps map[string]float64, zone string) metrics.Reading {
	v, ok := temps[zone]
	return metrics.Reading{Value: v, Known: ok}
}

func set(s *esphome.Sensor, r metrics.Reading) {
	if r.Known {
		s.Set(float32(r.Value))
	}
}

// inUse is what the slots are set to, the stop word, the hang-up word and the command words, which is
// what a purge has to leave alone.
func inUse() []string {
	saved := config.Get().Wake

	var ids []string
	for slot := range wakeword.Slots {
		if id := saved.Slot(slot).ID; id != "" {
			ids = append(ids, id)
		}
	}
	if id := saved.Stop.ModelID(); id != "" {
		ids = append(ids, id)
	}
	if id := saved.Hangup.ModelID(); id != "" {
		ids = append(ids, id)
	}
	for _, w := range saved.CommandWords() {
		if w.ID != "" {
			ids = append(ids, w.ID)
		}
	}
	return ids
}
