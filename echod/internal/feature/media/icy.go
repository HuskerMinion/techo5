package media

import (
	"bytes"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Internet radio says what it plays inside the stream itself. A SHOUTcast or Icecast server asked for
// it (the request header Icy-MetaData: 1) answers with icy-metaint: after every that many bytes of
// audio comes one length byte, times 16, and that many bytes of text, StreamTitle='Artist - Title';.
// A length of zero is no change. This is what internet radio players read, from VLC and mpd to the
// small ESP32 ones; a station that sends nothing there has nothing to say about its songs.

// icyMostEvery is the largest gap between metadata blocks taken: servers send 8 or 16 KiB.
const icyMostEvery = 1 << 20

// icyReader is a stream's audio with its metadata blocks taken out, telling onTitle each StreamTitle
// as it arrives.
type icyReader struct {
	r       io.Reader
	every   int
	left    int // audio bytes until the next block
	onTitle func(string)
	meta    [255 * 16]byte
}

// withICY is body without the metadata the server put in it: metaint is its icy-metaint header, empty
// for a server that put none in.
func withICY(body io.Reader, metaint string, onTitle func(string)) io.Reader {
	n, err := strconv.Atoi(strings.TrimSpace(metaint))
	if err != nil || n <= 0 || n > icyMostEvery {
		return body
	}
	return &icyReader{r: body, every: n, left: n, onTitle: onTitle}
}

func (c *icyReader) Read(p []byte) (int, error) {
	if c.left == 0 {
		if err := c.block(); err != nil {
			return 0, err
		}
		c.left = c.every
	}
	if len(p) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= n
	return n, err
}

// block reads one metadata block.
func (c *icyReader) block() error {
	var l [1]byte
	if _, err := io.ReadFull(c.r, l[:]); err != nil {
		return err
	}
	n := int(l[0]) * 16
	if n == 0 {
		return nil
	}
	b := c.meta[:n]
	if _, err := io.ReadFull(c.r, b); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return err
	}
	if t, ok := streamTitle(b); ok && c.onTitle != nil {
		c.onTitle(t)
	}
	return nil
}

// streamTitle is the StreamTitle of a metadata block, as UTF-8: a server that sends something else
// sends Latin-1, the format's own.
func streamTitle(b []byte) (string, bool) {
	b = bytes.TrimRight(b, "\x00")
	const key = "StreamTitle='"
	i := bytes.Index(b, []byte(key))
	if i < 0 {
		return "", false
	}
	b = b[i+len(key):]
	if j := bytes.Index(b, []byte("';")); j >= 0 {
		b = b[:j]
	} else {
		b = bytes.TrimSuffix(b, []byte("'"))
	}
	if utf8.Valid(b) {
		return dropControls(unescapeJSON(string(b))), true
	}
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return dropControls(unescapeJSON(string(r))), true
}

// dropControls takes the control characters out of a title, as sent or as \uXXXX escapes (a NUL, ^@, in
// the middle of one, the C1 controls of Latin-1): nothing on the screen or in Home Assistant should be
// handed them. A tab or a line break between words is a space.
func dropControls(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f':
			return ' '
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, s)
}

// unescapeJSON turns the \uXXXX escapes some stations send in a StreamTitle, written out as JSON would
// ("B.O.B \u0026 Hayley Williams"), into the characters they stand for.
func unescapeJSON(s string) string {
	if !strings.Contains(s, `\u`) {
		return s
	}
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+6 <= len(s) && s[i+1] == 'u' {
			if v, err := strconv.ParseUint(s[i+2:i+6], 16, 16); err == nil {
				r := rune(v)
				i += 5
				if !utf16.IsSurrogate(r) {
					out.WriteRune(r)
					continue
				}
				// A surrogate pair, for a character past the first 65536: a high half and then a low one.
				// A half without its other is dropped, and what follows it is kept ("\ud800\u0041" is A).
				if r < 0xdc00 && i+7 <= len(s) && s[i+1] == '\\' && s[i+2] == 'u' {
					if lo, err := strconv.ParseUint(s[i+3:i+7], 16, 16); err == nil && lo >= 0xdc00 && lo <= 0xdfff {
						out.WriteRune(utf16.DecodeRune(r, rune(lo)))
						i += 6
					}
				}
				continue
			}
		}
		out.WriteByte(s[i])
	}
	return out.String()
}

// sang keeps the StreamTitle t's station just sent, and tells sung when it is new and t still plays.
func (m *Stream) sang(t *track, song string) {
	m.mu.Lock()
	if m.track != t || t.song == song {
		m.mu.Unlock()
		return
	}
	t.song = song
	sung := m.sung
	m.mu.Unlock()
	if !t.guarded {
		slog.Debug("media: the station names what it plays", "song", song)
	}
	if sung != nil {
		sung(song)
	}
}

// Song is the StreamTitle the station playing last sent in its stream, as it sent it: empty for none,
// or for a track that is not a station's stream.
func (m *Stream) Song() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.track == nil {
		return ""
	}
	return m.track.song
}
