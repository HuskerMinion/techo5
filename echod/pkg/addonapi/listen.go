package addonapi

// Longer listening (listen1, #1182): an add-on's answer to a command the device's own voice assistant
// called may ask the device to go on listening once the answer has been said, so that the next step of a
// recipe can be asked for without the wake word. The device keeps the rest for itself: how long at the
// most, which the owner sets on the add-on's card, the sign on the screen, and what ends it. The add-on
// is never given what is heard; it goes to the voice service, as any question does.

// LevelListen1 is the catalog requires level for longer listening (listen.longer).
const LevelListen1 = "listen1"

// CapListenLonger lets a command.reply carry listen_seconds. It is in bold: whatever is said near the
// device in that time goes to the voice service. It needs CapAssistant.
const CapListenLonger = "listen.longer"

const (
	// MaxListenSeconds is the longest an answer may ask for. The owner's choice for the add-on, from
	// MinListenLimit up to this and DefaultListenLimit until they make one, is the most it is given.
	MaxListenSeconds   = 90
	MinListenLimit     = 20
	DefaultListenLimit = 30
)
