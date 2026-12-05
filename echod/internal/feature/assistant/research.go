package assistant

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/llm"
	"github.com/HuskerMinion/techo5/echod/internal/lib/realtime"
)

// The web for Gemini's realtime voice. The voice model has no search of its own on a free key, so its
// web_search asks the 2.5 model, which has one, and hands back what that found for the voice model to
// answer from (realtime.Ask). With a search server set (config.Brain.Search) the tools of web.go are
// offered instead.

// researchWithin is how long a search may take; most take under ten seconds.
const researchWithin = 30 * time.Second

// ask is realtime.Ask; a variable for the tests.
var ask = realtime.Ask

// geminiAsk is the key and endpoint questions to Gemini go to; ok only while realtime voice is Gemini's.
func geminiAsk() (c realtime.Config, ok bool) {
	rc := config.Get().Realtime
	return realtime.Config{Key: rc.Key, Endpoint: rc.Endpoint},
		rc.Provider == realtime.Gemini && (rc.Key != "" || rc.Endpoint != "")
}

// researches is whether web_search is the researcher's.
func researches() bool {
	_, ok := geminiAsk()
	return ok && config.Get().Brain.Search == ""
}

func researchTools() []tool {
	if !researches() {
		return nil
	}
	return []tool{
		{llm.Tool{Name: "web_search", Description: "Ask a researcher who searches the web and reports what it found. Use it for anything current or that you are not sure of: sports scores and schedules, news, weather elsewhere, business hours, prices.",
			Parameters: object(map[string]any{"query": str("What to find out, as a whole question, naming the place and the day where they matter.")}, "query")},
			func(a map[string]any) (string, error) { return research(argString(a, "query")) }},
	}
}

func research(query string) (string, error) {
	if query == "" {
		return "", errors.New("nothing to search for")
	}
	c, _ := geminiAsk()
	now := time.Now()
	who := fmt.Sprintf("You are a web researcher for a voice assistant. Search the web and report the facts that answer the question, with their dates and numbers, in a few plain sentences. If you cannot find them, say so. It is now %s, time zone %s.",
		now.Format("Monday, January 2, 2006, 3:04 PM"), now.Location())
	if p := config.Get().Home.Place.Name; p != "" {
		who += " The question is asked in " + p + "."
	}
	ctx, cancel := context.WithTimeout(context.Background(), researchWithin)
	defer cancel()
	return ask(ctx, c, who, query, true)
}
