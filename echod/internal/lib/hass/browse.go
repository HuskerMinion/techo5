package hass

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// Media is one entry of a media browser listing: a station, or a folder of them.
type Media struct {
	Title     string  `json:"title"`
	ID        string  `json:"media_content_id"`
	Kind      string  `json:"media_content_type"`
	CanPlay   bool    `json:"can_play"`
	CanExpand bool    `json:"can_expand"` // a folder
	Thumb     string  `json:"thumbnail"`
	Children  []Media `json:"children"`
}

// wsReadLimit is the most one websocket message from Home Assistant may be.
const wsReadLimit = 16 << 20

// wsSession is one authenticated websocket connection to Home Assistant, for one or several
// commands. Home Assistant only offers media browsing and resolving over this API, so a connection
// is opened for a question (or a walk of a folder tree) rather than kept around for the rare use
// these get.
type wsSession struct {
	conn *websocket.Conn
	next int
	// deadline is the caller's own deadline, if it gave one, and the zero time otherwise. Every command is
	// bounded by it as well as by its own thirty seconds: a caller that gave the connection five seconds
	// does not get thirty out of the next one, which is the difference between a lookup that gives up and
	// a caller that waits. It is the caller's, not this handshake's, so a walk that may run for minutes is
	// not cut off thirty seconds in.
	deadline time.Time
	// acc is the access it was opened with, for what is learned of it on the way (adminFor).
	acc access
}

// wsOpen dials and authenticates. The caller closes the connection.
func (c *Client) wsOpen(ctx context.Context) (*wsSession, error) {
	acc, err := c.token(ctx, false) // a sign-in's renewed when it is about to run out (signin.go)
	if err != nil {
		return nil, err
	}
	if acc.URL == "" || acc.Token == "" {
		return nil, errors.New("hass: no access configured")
	}
	// What the caller gave, read before the wrap below: kept for the commands that follow, so their bound
	// is the caller's own and each still gets its own thirty seconds. Reading it after the wrap would make
	// every session thirty seconds long, and a caller that wanted longer would find every later command
	// failing once those thirty were up.
	caller, _ := ctx.Deadline()
	// The dial and the handshake get their own thirty seconds, or the caller's if that is shorter.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	dl, _ := ctx.Deadline()

	url := "ws" + strings.TrimPrefix(acc.URL, "http") + "/api/websocket"
	conn, resp, err := websocket.DefaultDialer.DialContext(ctx, url, http.Header{})
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	if err != nil {
		return nil, fmt.Errorf("hass: websocket: %w", err)
	}
	// One message from Home Assistant is read whole into memory, and any of its users or integrations
	// can make one big (a state with a huge attribute, an event). A media browse of a large folder is
	// the biggest that is meant, well under this.
	conn.SetReadLimit(wsReadLimit)
	if !dl.IsZero() {
		_ = conn.SetReadDeadline(dl)
		_ = conn.SetWriteDeadline(dl)
	}
	var hello struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	if err := conn.ReadJSON(&hello); err != nil {
		conn.Close()
		return nil, err
	}
	if err := conn.WriteJSON(map[string]string{"type": "auth", "access_token": acc.Token}); err != nil {
		conn.Close()
		return nil, err
	}
	if err := conn.ReadJSON(&hello); err != nil {
		conn.Close()
		return nil, err
	}
	if hello.Type == "auth_ok" || hello.Type == "auth_invalid" {
		c.heard(acc.Token, hello.Type == "auth_ok")
	}
	if hello.Type != "auth_ok" {
		conn.Close()
		return nil, fmt.Errorf("hass: websocket auth: %s %s", hello.Type, hello.Message)
	}
	return &wsSession{conn: conn, deadline: caller, acc: acc}, nil
}

// call sends one command and returns its raw result, allowing it 30 seconds or what is left of the
// context the connection was opened with, whichever ends first.
func (s *wsSession) call(cmd map[string]any) (json.RawMessage, error) {
	s.next++
	id := s.next
	cmd["id"] = id
	dl := time.Now().Add(30 * time.Second)
	if !s.deadline.IsZero() && s.deadline.Before(dl) {
		dl = s.deadline
	}
	_ = s.conn.SetReadDeadline(dl)
	_ = s.conn.SetWriteDeadline(dl)
	if err := s.conn.WriteJSON(cmd); err != nil {
		return nil, err
	}
	for {
		var res struct {
			ID      int             `json:"id"`
			Type    string          `json:"type"`
			Success bool            `json:"success"`
			Result  json.RawMessage `json:"result"`
			Error   struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := s.conn.ReadJSON(&res); err != nil {
			return nil, err
		}
		if res.ID != id || res.Type != "result" {
			continue
		}
		if !res.Success {
			return nil, &CommandError{Command: fmt.Sprint(cmd["type"]), Code: res.Error.Code, Message: res.Error.Message}
		}
		return res.Result, nil
	}
}

// render has Home Assistant render a template once and returns the text. It is the websocket's
// render_template, which any user may ask for, where the REST API's /api/template is an administrator's
// only: Home Assistant counts its refusal as a failed login, and a device whose token is not an
// administrator's was banned for them (#796). The command answers with a subscription: its result
// first, then the rendering as an event, which is all that is waited for.
func (s *wsSession) render(text string) (string, error) {
	s.next++
	id := s.next
	// report_errors, so a template that fails says so at once rather than leaving the wait to run out.
	cmd := map[string]any{"id": id, "type": "render_template", "template": text, "report_errors": true}
	dl := time.Now().Add(30 * time.Second)
	if !s.deadline.IsZero() && s.deadline.Before(dl) {
		dl = s.deadline
	}
	_ = s.conn.SetReadDeadline(dl)
	_ = s.conn.SetWriteDeadline(dl)
	if err := s.conn.WriteJSON(cmd); err != nil {
		return "", err
	}
	for {
		var res struct {
			ID      int             `json:"id"`
			Type    string          `json:"type"`
			Success bool            `json:"success"`
			Event   json.RawMessage `json:"event"`
			Error   struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := s.conn.ReadJSON(&res); err != nil {
			return "", err
		}
		if res.ID != id {
			continue
		}
		switch res.Type {
		case "result":
			if !res.Success {
				return "", &CommandError{Command: "render_template", Code: res.Error.Code, Message: res.Error.Message}
			}
		case "event":
			var ev struct {
				Error string `json:"error"`
				Level string `json:"level"`
			}
			if text, ok := templateResult(res.Event); ok {
				return text, nil
			}
			// A warning (an undefined variable, say) comes the same way, ahead of the rendering.
			if json.Unmarshal(res.Event, &ev) == nil && ev.Error != "" && ev.Level == "ERROR" {
				return "", &CommandError{Command: "render_template", Code: "template_error", Message: ev.Error}
			}
		}
	}
}

// templateResult is the text of a render_template event, which Home Assistant sends as the type the
// rendering parsed to: a string, a number, or a list or mapping. False when it carries no result.
func templateResult(raw json.RawMessage) (string, bool) {
	var ev struct {
		Result any `json:"result"`
	}
	if json.Unmarshal(raw, &ev) != nil || ev.Result == nil {
		return "", false
	}
	switch v := ev.Result.(type) {
	case string:
		return v, true
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), true
	default:
		b, _ := json.Marshal(v)
		return string(b), true
	}
}

// CommandError is a websocket command Home Assistant answered with a failure: its code and message, so
// a caller can tell one failure from another without reading the text of the whole error.
type CommandError struct {
	Command, Code, Message string
}

func (e *CommandError) Error() string {
	return fmt.Sprintf("hass: %s: %s %s", e.Command, e.Code, e.Message)
}

// UnknownMediaSource is whether err is Home Assistant saying it has no media source by that domain
// (media-source://<domain>/...): the integration behind it is not set up, rather than failing.
func UnknownMediaSource(err error, domain string) bool {
	var ce *CommandError
	if !errors.As(err, &ce) {
		return false
	}
	// The code is browse_media_failed for every browse that fails; the message is what names this one,
	// "Unknown media source: radio_browser", which Home Assistant may wrap in its own words before it.
	return strings.Contains(strings.ToLower(ce.Message), "unknown media source: "+strings.ToLower(domain))
}

// wsCall opens a connection for one command and returns its raw result.
func (c *Client) wsCall(ctx context.Context, cmd map[string]any) (json.RawMessage, error) {
	s, err := c.wsOpen(ctx)
	if err != nil {
		return nil, err
	}
	defer s.conn.Close()
	return s.call(cmd)
}

// BrowseStats is what a BrowseTreeFiltered walk saw: how many folders it listed and how many
// subfolders it passed over because they were system folders or matched the caller's skip filter.
type BrowseStats struct {
	Walked  int
	Skipped int
}

// BrowseTree lists root and the folders under it, breadth first, over one connection, handing each
// listing to visit, which returns false to stop the walk. At most maxFolders are listed. A subfolder
// Home Assistant refuses to list is passed over; a broken connection, a timeout, or the root failing
// ends the walk with an error.
func (c *Client) BrowseTree(ctx context.Context, root string, maxFolders int, visit func(Media) bool) error {
	_, err := c.BrowseTreeFiltered(ctx, root, maxFolders, nil, visit)
	return err
}

// BrowseTreeFiltered is BrowseTree with a filter on subfolders and a count of what was walked and
// left out. skip receives each subfolder's path relative to root (separated by '/') and its entry,
// and returning true keeps the walk from listing that folder or anything under it. System folders
// are always left out.
func (c *Client) BrowseTreeFiltered(ctx context.Context, root string, maxFolders int, skip func(rel string, ch Media) bool, visit func(Media) bool) (BrowseStats, error) {
	s, err := c.wsOpen(ctx)
	if err != nil {
		return BrowseStats{}, err
	}
	defer s.conn.Close()
	type item struct {
		id  string
		rel string
	}
	queue := []item{{id: root}}
	var stats BrowseStats
	for n := 0; len(queue) > 0 && n < maxFolders; n++ {
		if ctx.Err() != nil {
			return stats, ctx.Err()
		}
		cur := queue[0]
		queue = queue[1:]
		out, err := s.call(map[string]any{"type": "media_source/browse_media", "media_content_id": cur.id})
		if err != nil {
			var ce *CommandError
			if cur.id == root || !errors.As(err, &ce) {
				return stats, err
			}
			continue
		}
		var m Media
		if json.Unmarshal(out, &m) != nil {
			continue
		}
		stats.Walked++
		if !visit(m) {
			return stats, nil
		}
		if maxFolders <= 1 {
			continue
		}
		for _, ch := range m.Children {
			if !ch.CanExpand {
				continue
			}
			seg := folderSegment(ch)
			rel := seg
			if cur.rel != "" && seg != "" {
				rel = cur.rel + "/" + seg
			}
			if SystemFolder(ch) || (skip != nil && skip(rel, ch)) {
				stats.Skipped++
				continue
			}
			queue = append(queue, item{id: ch.ID, rel: rel})
		}
	}
	return stats, nil
}

// folderSegment is a media folder's own name: its title when Home Assistant gave one, else the last
// meaningful segment of its id (ignoring a trailing "/." from media_dirs).
func folderSegment(m Media) string {
	if name := strings.Trim(m.Title, "/"); name != "" && name != "." {
		return name
	}
	id := strings.TrimRight(m.ID, "/")
	for strings.HasSuffix(id, "/.") {
		id = strings.TrimRight(strings.TrimSuffix(id, "/."), "/")
	}
	seg := id[strings.LastIndex(id, "/")+1:]
	if s, err := url.PathUnescape(seg); err == nil {
		seg = s
	}
	return seg
}

// SystemFolder is whether a folder is one a NAS or an operating system keeps for itself beside
// people's files: Synology's @eaDir (a thumbnail of every photo, under every folder) and #recycle,
// QNAP's .@__thumb and @Recycle, snapshots, and a trash or recycle bin. Their pictures are copies or
// leftovers, never what someone put in the folder, so a walk for photos does not go into them (#940).
func SystemFolder(m Media) bool {
	name := strings.ToLower(folderSegment(m))
	switch name {
	case "@eadir", "#recycle", "#snapshot", ".@__thumb", "@recycle", "@recently-snapshot", "$recycle.bin",
		".trash", ".trashes", "lost+found", ".snapshot", ".snapshots", "@sharebin":
		return true
	}
	return strings.HasPrefix(name, ".trash-")
}

// Browse lists a media source folder, like media-source://radio_browser/local.
func (c *Client) Browse(ctx context.Context, id string) (Media, error) {
	out, err := c.wsCall(ctx, map[string]any{"type": "media_source/browse_media", "media_content_id": id})
	if err != nil {
		return Media{}, err
	}
	var m Media
	return m, json.Unmarshal(out, &m)
}

// Resolved is a media source item resolved to something fetchable: a URL (Home Assistant's own,
// or an absolute one an external source handed back) and its MIME type.
type Resolved struct {
	URL  string `json:"url"`
	MIME string `json:"mime_type"`
}

// ResolveMedia turns a media source id — usually one of Browse's playable children — into a
// fetchable URL. The URL may be relative to Home Assistant or, for some sources, already absolute.
func (c *Client) ResolveMedia(ctx context.Context, id string) (Resolved, error) {
	out, err := c.wsCall(ctx, map[string]any{"type": "media_source/resolve_media", "media_content_id": id})
	if err != nil {
		return Resolved{}, err
	}
	var r Resolved
	return r, json.Unmarshal(out, &r)
}
