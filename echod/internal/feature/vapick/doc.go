// Package vapick shows a Video Assistant search on this screen so its results can be chosen by a
// finger (docs/video-search-pick-plan.md).
//
// Home Assistant's Video Assistant integration searches when a voice request could match several
// videos, and calls this device's show_pick action with the words that were said. The device asks the
// server (GET /api/search), puts the list on the screen with its posters, and waits: a tap on a row
// goes back to the server (POST /api/play, naming this device's player), the server resolves the
// stream for this device and plays it through the ordinary play_video path, and the list closes as
// the video takes the screen. Nobody tapping within pickShown closes it with nothing played.
//
// The device stays dumb about the content on purpose: it knows the server's address, its token and
// which player it is there, and nothing about libraries, streams or episodes. Everything that knows
// what a title means lives on the server.
package vapick
