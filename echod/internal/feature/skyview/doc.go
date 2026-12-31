// Package skyview is the Sky screen's data: a map around home, the rain radar over it and the aircraft
// in the air, fetched and kept by the device; display's render_sky.go draws it. Nothing is a web view:
// the map is tiles composed here, the aircraft are positions drawn over them.
//
// The map is OpenStreetMap's own tiles, darkened on the device for a screen in a dark room (or as they
// come, "map": "osm"), fetched two at a time with TECHO5's User-Agent as the tile policy asks, and
// kept on /data for two weeks (tiles.go): a map once seen is not asked again, and a pan over known
// ground costs nothing. The radar is RainViewer's newest frame, the source the clock's rain map already
// uses; its free tiles stop at zoom 7, so at closer zooms its tile is cut and enlarged once and kept.
//
// The aircraft come from adsb.lol, a free community ADS-B network (its data under the ODbL, credited on
// the screen), or from a receiver of the owner's own, a dump1090 or readsb whose aircraft.json is named
// in "dump1090". "aircraft" picks one ("adsblol", "dump1090") or none ("off"); "auto", the default, is
// the receiver where one is named.
//
// Aircraft and the radar are fetched only while the screen shows the map, and for a minute after:
// adsb.lol every eight seconds, a receiver every three, the radar's list of frames every five minutes.
// Between two answers each aircraft is moved along its track at its speed, so they glide rather than
// jump. adsb.lol is asked about a circle around the map's middle, its place rounded to 0.05 degrees.
//
// The Sky switch in Home Assistant turns it on (display/sky_screen.go). What else there is to choose is
// in sky.json in the state directory (/data/misc/techo5/sky.json), read again when it changes; every
// field may be left out, and so may the file:
//
//	{
//	  "aircraft": "auto", "dump1090": "http://receiver.local/tar1090/data/aircraft.json",
//	  "radius_km": 150, "map": "dark", "radar": true, "lat": 0, "lon": 0, "zoom": 9
//	}
//
// lat and lon replace home's place from Home Assistant; zoom is where the map opens (5 to 13).
package skyview
