package home

import "testing"

// A date in a photo's or folder's name is found with or without an extension, including a dotted date
// whose day would otherwise be taken for one.
func TestParseDateFromName(t *testing.T) {
	want := photoDate{Year: 2018, Month: 5, Day: 12}
	for _, name := range []string{
		"2018-05-12.jpg", "IMG_20180512_101500.jpg", "2018.05.12", "Trip 2018.05.12",
		"photos/2018_05_12", "2018.05.12.heic",
	} {
		if got := parseDateFromName(name); got != want {
			t.Errorf("%q: %+v, want %+v", name, got, want)
		}
	}
}
