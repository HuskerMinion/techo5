package assistant

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	player "github.com/HuskerMinion/techo5/echod/internal/feature/lavalink"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/lib/lavalink"
	"github.com/HuskerMinion/techo5/echod/internal/lib/llm"
)

// Songs through a Lavalink server (config.Lavalink). Offered only once one is set up. The names it
// answers with are YouTube's, written by anybody, so play_song counts as reading outside words
// (readsTheWeb).

// mostQueued is how many songs of a search are lined up for a mood, a genre or an artist.
const mostQueued = 20

func lavalinkTools() []tool {
	if !config.Get().Lavalink.Set() {
		return nil
	}
	return []tool{
		{llm.Tool{
			Name:        "play_song",
			Description: "Find music on YouTube Music and play it on this device: a song by its title, or songs for a mood, a genre, an activity or an artist. Not for radio stations.",
			Parameters: object(map[string]any{
				"query": str("What to search for. For a title, the title and the artist if said. For a mood or genre, a few search words, like \"chill lofi\" or \"musica italiana anni 80\"."),
				"kind": map[string]any{
					"type": "string", "enum": []string{"song", "mix"},
					"description": "song for one particular song; mix for a mood, genre, activity or artist, which plays one song after another.",
				},
			}, "query", "kind"),
		}, func(a map[string]any) (string, error) {
			return playSong(argString(a, "query"), argString(a, "kind") == "mix")
		}},
		{llm.Tool{
			Name:        "skip_song",
			Description: "Go to the next or the previous song of the music playing now.",
			Parameters: object(map[string]any{
				"direction": map[string]any{"type": "string", "enum": []string{"next", "previous"}},
			}, "direction"),
		}, func(a map[string]any) (string, error) {
			t, step := media.TransportNext, 1
			if argString(a, "direction") == "previous" {
				t, step = media.TransportPrevious, -1
			}
			// Our own queue is asked directly, so that its end is said rather than answered "skipped".
			if media.Get().Receiving() == home.LavalinkName {
				if err := player.Skip(step); err != nil {
					return "", err
				}
				return "skipped", nil
			}
			if !media.Get().SkipReaches() {
				return "", errors.New("nothing playing now can be skipped")
			}
			media.Get().Transport(t)
			return "skipped", nil
		}},
	}
}

// playSong searches and plays: one song, or the whole of what was found in turn.
func playSong(query string, mix bool) (string, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return "", errors.New("nothing was named to play")
	}
	c := config.Get().Lavalink
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	found, err := lavalink.Client{URL: c.URL, Password: c.Password}.Search(ctx, query)
	if err != nil {
		return "", err
	}
	if len(found) == 0 {
		return "", fmt.Errorf("nothing was found for %q", query)
	}
	// One song keeps the next two matches behind it only as stand-ins: if the first cannot be played
	// the next is tried, but the queue ends with the song asked for.
	songs := found[:min(len(found), mostQueued)]
	if !mix {
		// Only a song that holds what was asked for is played: otherwise the nearest one is a different
		// song, and the person hears the wrong one. What was found is said instead, to ask about.
		songs = closeMatches(query, songs)
		if len(songs) == 0 {
			return noMatchSaid(query, found), nil
		}
	}
	var started lavalink.Track
	if mix {
		started, err = player.Play(songs)
	} else {
		for _, song := range songs[:min(len(songs), 3)] {
			if started, err = player.Play([]lavalink.Track{song}); err == nil {
				break
			}
		}
	}
	if err != nil {
		return "", err
	}
	said := fmt.Sprintf("playing %q by %q", sayName(started.Title), sayName(started.Author))
	if mix && len(songs) > 1 {
		said += fmt.Sprintf(", with %d more songs after it", len(songs)-1)
	}
	return said, nil
}

// noMatchSaid tells the model that nothing was played, and what the search found instead.
func noMatchSaid(query string, found []lavalink.Track) string {
	var near []string
	for _, s := range found[:min(len(found), 4)] {
		near = append(near, fmt.Sprintf("%q by %q", sayName(s.Title), sayName(s.Author)))
	}
	return fmt.Sprintf("nothing was played: no result is %q. The nearest were %s. Say so, and ask which one is meant "+
		"or for the title and artist again; do not play another song in its place.", query, strings.Join(near, "; "))
}

// sayName keeps a name from YouTube short enough to say.
func sayName(s string) string {
	if r := []rune(s); len(r) > 80 {
		return string(r[:80])
	}
	return s
}
