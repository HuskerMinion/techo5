package diag

import (
	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The house word sensor's two states. Only whether there is a word: never the word, its length or
// anything made from it, since the sensor's history is kept by Home Assistant and shown to anybody
// who can open the device page.
const (
	houseWordSet    = "Set"
	houseWordNotSet = "Not set"
)

// houseWord says whether this device has a house word (#785). Without one, nearest device answers,
// announcements, the intercom and shared settings do nothing, and until now only the log and the
// setup page said so: on the device page a device without one looked like the rest.
type houseWord struct {
	sensor *esphome.TextSensor
}

func newHouseWord() *houseWord {
	return &houseWord{sensor: &esphome.TextSensor{
		Base: esphome.Base{
			ObjectID: "house_word", Name: "House word", Icon: "mdi:home-lock",
			Category: esphome.CategoryDiagnostic,
		},
	}}
}

// houseWordState is what the sensor shows for word.
func houseWordState(word string) string {
	if word == "" {
		return houseWordNotSet
	}
	return houseWordSet
}

// follow publishes whether word is set, and only when that changed, so the sample on every interval
// adds nothing to Home Assistant's recorder.
func (h *houseWord) follow(word string, force bool) {
	state := houseWordState(word)
	if !force && h.sensor.Get() == state {
		return
	}
	h.sensor.Set(state)
}

// HouseWordChanged publishes whether the device has a house word now. The setup page calls it once a
// word is saved or cleared, so the device page shows it at once rather than on the next sample.
func HouseWordChanged() {
	Get().house.follow(config.Get().Home.HouseWord, false)
}
