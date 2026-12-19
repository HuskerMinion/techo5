//go:build panel

package addons

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// nullStream is a stream that carries nothing: enough for the supervisor's wiring, which hands the
// stream to the API and records that it was asked to serve one.
type nullStream struct{}

func (nullStream) Read([]byte) (int, error)    { return 0, io.EOF }
func (nullStream) Write(p []byte) (int, error) { return len(p), nil }
func (nullStream) Close() error                { return nil }

// On a Panel the API reaches the add-on as its own standard input and output: the supervisor hands
// the grant to the host's Serve for every start and names no socket. The stream itself is served
// by pkg/addonapi/serve (TestServePipe there); what this checks is that the supervisor wires it up.
func TestAnAPIAddonIsGivenItsStream(t *testing.T) {
	r := newRig(t)
	api := &fakeAPI{}
	r.m.SetAPI(api)
	v := r.apiVersion("meals", "0.1.0")
	r.serve(catalog.Catalog{Format: 2, Serial: 1, Addons: []catalog.Addon{entry("meals", v)}})
	r.run()
	if err := r.m.Install(context.Background(), "meals", "0.1.0", r.shown("meals", "0.1.0"), true); err != nil {
		t.Fatal(err)
	}
	r.waitState("meals", StateRunning)
	sp := r.procs.last().spec
	if sp.Serve == nil {
		t.Fatal("the add-on was started with no stream to the API")
	}
	if !slices.Contains(sp.Env, addonapi.EnvStdio+"=1") {
		t.Errorf("environment: %q", sp.Env)
	}
	if slices.ContainsFunc(sp.Env, func(e string) bool { return strings.HasPrefix(e, addonapi.EnvSocket+"=") }) {
		t.Errorf("a Panel names no socket: %q", sp.Env)
	}
	if sp.MemoryMB != v.MemoryMB {
		t.Errorf("memory cap %d, the manifest says %d", sp.MemoryMB, v.MemoryMB)
	}
	// The stream, when the host opens one, is served with this add-on's grant.
	if err := sp.Serve(nullStream{}); err != nil {
		t.Errorf("serving the stream: %v", err)
	}
	if got := api.saw(); !slices.Contains(got, "serve meals") {
		t.Errorf("the stream was not served with the grant: %v", got)
	}
	api.mu.Lock()
	g := api.opened[0]
	api.mu.Unlock()
	if !slices.Equal(g.Capabilities(), []string{"commands", "speak", "settings"}) || g.Dir != r.dir("meals") {
		t.Errorf("grant %+v", g)
	}
}
