package media

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"
)

// A station's address is often its playlist rather than its stream: a .pls or .m3u file of a few lines
// that names the stream, sometimes several mirrors of it. Radio players open the file and play the
// first stream in it, and so does the device, rather than hand the file to a music library that takes
// it for a playlist of songs to skip through. HLS, an .m3u8 of segments (#EXT-X- lines), is not such a
// file: it stays a stream the device does not play.

// playlistMost is the most of a body looked at for a playlist: they are a few hundred bytes.
const playlistMost = 16 << 10

// playlistHops is how many playlists may lead to one another before a stream: a .pls on a station's
// site that names the stream's own .m3u is two.
const playlistHops = 3

// playlistTypes are what servers call a .pls or an .m3u. HLS is sent as the last two as well, and is
// told apart by its lines.
var playlistTypes = []string{"audio/x-scpls", "application/pls+xml", "audio/scpls", "audio/x-mpegurl",
	"audio/mpegurl", "application/x-mpegurl", "application/vnd.apple.mpegurl"}

// playlistEntry is the first stream a playlist body names, resolved against base, the address it came
// from; ok is false when body is not a playlist (audio, HLS, or anything else).
func playlistEntry(body *bufio.Reader, contentType, base string) (entry string, ok bool) {
	ct := strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
	// A glance at what has arrived first: audio is not held up waiting for more of it.
	if _, err := body.Peek(1); err != nil {
		return "", false
	}
	glance, _ := body.Peek(min(64, body.Buffered()))
	if !looksLikePlaylist(glance, ct) {
		return "", false
	}
	head, _ := body.Peek(min(playlistMost, body.Size()))
	text := strings.TrimLeft(string(bytes.TrimPrefix(head, []byte("\xef\xbb\xbf"))), " \t\r\n")
	isPLS := strings.HasPrefix(strings.ToLower(text), "[playlist]")
	if !utf8.ValidString(text) || strings.Contains(text, "#EXT-X-") {
		return "", false
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if isPLS {
			k, v, found := strings.Cut(line, "=")
			if !found || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(k)), "file") {
				continue
			}
			line = strings.TrimSpace(v)
		} else if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if u, ok := resolveEntry(base, line); ok {
			return u, true
		}
	}
	return "", false
}

// looksLikePlaylist is whether a body's first bytes start a .pls or an .m3u: its header, or for a
// server that calls it a playlist or text, an address.
func looksLikePlaylist(glance []byte, ct string) bool {
	text := strings.ToLower(strings.TrimLeft(string(bytes.TrimPrefix(glance, []byte("\xef\xbb\xbf"))), " \t\r\n"))
	if strings.HasPrefix(text, "[playlist]") || strings.HasPrefix(text, "#extm3u") {
		return true
	}
	return (slices.Contains(playlistTypes, ct) || strings.HasPrefix(ct, "text/")) && strings.HasPrefix(text, "http")
}

// resolveEntry is a playlist's line as an http or https address, relative ones taken from base.
func resolveEntry(base, line string) (string, bool) {
	ref, err := url.Parse(line)
	if err != nil {
		return "", false
	}
	if b, err := url.Parse(base); err == nil {
		ref = b.ResolveReference(ref)
	}
	if ref.Scheme != "http" && ref.Scheme != "https" || ref.Host == "" {
		return "", false
	}
	return ref.String(), true
}

// hopAllowed is whether the stream a playlist names, entry, may be fetched for t: a station on the
// internet may not name an address on the home network, any more than it may redirect to one
// (streamClient). An add-on's is guarded where it connects instead (guardedClient).
func hopAllowed(ctx context.Context, t *track, entry string) error {
	if t.guarded {
		return nil
	}
	u, err := url.Parse(entry)
	if err != nil {
		return err
	}
	if from, ok := ctx.Value(stationKey{}).(string); ok && intoHome(from, u.Hostname()) {
		return errors.New("a station's playlist on the internet named an address on the home network")
	}
	return nil
}
