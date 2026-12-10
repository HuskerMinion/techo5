package boot

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/tlsskip"
)

type restorerStub struct {
	name    string
	restore func(config.Config)
}

func (r *restorerStub) Name() string            { return r.name }
func (r *restorerStub) Restore(c config.Config) { r.restore(c) }

// Components registered in earlier phases (such as home at Device order 36) restore before diag
// (Network order 90) and can start HTTPS requests during Restore. restoreComponents must apply
// the saved InsecureTLS setting before walking the registry.
func TestRestoreComponentsAppliesTLSSkipBeforeEarlyRestorers(t *testing.T) {
	t.Cleanup(func() { tlsskip.Set(false) })

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()

	client := &http.Client{Transport: tlsskip.Wrap(&http.Transport{})}
	fetch := func() error {
		resp, err := client.Get(srv.URL)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		_, err = io.ReadAll(resp.Body)
		return err
	}

	var (
		earlySawOn         bool
		earlyFetchErr      error
		earlyRanBeforeDiag bool
		diagRestored       bool
	)

	reg := component.New()
	reg.Add(component.Network, &restorerStub{
		name: "diag",
		restore: func(config.Config) {
			diagRestored = true
		},
	}, component.Order(90))
	reg.Add(component.Device, &restorerStub{
		name: "early",
		restore: func(config.Config) {
			earlyRanBeforeDiag = !diagRestored
			earlySawOn = tlsskip.On()
			earlyFetchErr = fetch()
		},
	}, component.Order(36))

	tlsskip.Set(false)
	cfg := config.Defaults()
	cfg.Diag.InsecureTLS = true
	restoreComponents(reg, cfg)

	if !earlyRanBeforeDiag || !diagRestored {
		t.Fatalf("unexpected restore order: earlyRanBeforeDiag=%v diagRestored=%v", earlyRanBeforeDiag, diagRestored)
	}
	if !earlySawOn {
		t.Fatal("early Device-phase restorer saw tlsskip.On() = false, want true")
	}
	if earlyFetchErr != nil {
		t.Fatalf("early Device-phase HTTPS fetch with InsecureTLS=true failed: %v", earlyFetchErr)
	}

	// Turning it back off via config restores strict verification before early restorers run.
	diagRestored = false
	earlyRanBeforeDiag = false
	tlsskip.Set(true)
	cfg.Diag.InsecureTLS = false
	restoreComponents(reg, cfg)

	if !earlyRanBeforeDiag || !diagRestored {
		t.Fatalf("unexpected restore order on off pass: earlyRanBeforeDiag=%v diagRestored=%v", earlyRanBeforeDiag, diagRestored)
	}
	if earlySawOn {
		t.Fatal("early Device-phase restorer saw tlsskip.On() = true, want false")
	}
	if earlyFetchErr == nil || !strings.Contains(earlyFetchErr.Error(), "certificate") {
		t.Fatalf("early Device-phase HTTPS fetch with InsecureTLS=false: want certificate error, got %v", earlyFetchErr)
	}
}
