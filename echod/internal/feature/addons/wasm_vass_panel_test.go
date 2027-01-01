//go:build panel

package addons

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// screenDevice is a quiet device with a screen: the Picker checks there is one to draw on.
type screenDevice struct{ quietDevice }

func (screenDevice) Info() addonapi.Device {
	return addonapi.Device{Family: "panel", Language: "en", Width: 1280, Height: 800}
}

// The real first artifact end to end: the Video Assistant Picker (techo5-vass) compiled to wasip1,
// started by the host with its stdio bridged to a real serve.Server — hello, welcome, a pick
// command and its reply — exactly as keep wires it on a Panel. Needs the module: TECHO5_VASS_WASM
// names the .wasm built from techo5-vass against this core.
func TestWasmVassEndToEnd(t *testing.T) {
	path := os.Getenv("TECHO5_VASS_WASM")
	if path == "" {
		t.Skip("TECHO5_VASS_WASM does not name a techo5-vass wasm module")
	}
	t.Cleanup(func() { finishWasm(path) })
	dir := t.TempDir()
	srv := serve.New(filepath.Join(dir, "run"), screenDevice{}, nil)
	var log bytes.Buffer
	sp := spec{
		ID:       "techo5-vass",
		Path:     path,
		MemoryMB: 25,
		Out:      &log,
		Env:      []string{addonapi.EnvStdio + "=1", "TECHO5_ADDON=techo5-vass"},
		Serve: func(rw io.ReadWriteCloser) error {
			return srv.ServePipe(serve.Grant{
				ID: "techo5-vass", UID: 1001,
				Caps:     []string{addonapi.CapCommands, addonapi.CapSettings, addonapi.CapScreen, addonapi.CapScreenFull, addonapi.CapKeepAwake},
				Commands: []addonapi.Command{{Name: "pick", Args: map[string]addonapi.Arg{"query": {Type: "string", Max: 512, Required: true}}}},
			}, rw)
		},
	}
	start := time.Now()
	p, err := runWasm(sp)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// The Picker answers a pick. Unconfigured it answers with its reason — an ok:false reply is the
	// whole loop completed: hello, welcome, command, command.reply across the bridge. Until it has
	// said hello the server says it is not connected: that answer means wait, not fail.
	var reply string
	exited := make(chan error, 1)
	go func() { exited <- p.Wait() }()
	for {
		reply, err = srv.Command(ctx, "techo5-vass", "pick", map[string]any{"query": "the matrix"}, "test", true)
		if err == nil || !strings.Contains(err.Error(), "not connected to the device") {
			break
		}
		select {
		case e := <-exited:
			t.Fatalf("the module exited before greeting: %v (log: %s)", e, log.String())
		case <-ctx.Done():
			t.Fatalf("the Picker never greeted the device: %v (log: %s)", err, log.String())
		case <-time.After(200 * time.Millisecond):
		}
	}
	if err != nil {
		t.Logf("the Picker answered with its reason: %v", err)
	} else {
		t.Logf("the Picker answered: %s", reply)
	}
	t.Logf("hello to reply in %v", time.Since(start))
	if srv.Connected("techo5-vass") == 0 {
		t.Fatalf("the module is gone: (log: %s)", log.String())
	}
}
