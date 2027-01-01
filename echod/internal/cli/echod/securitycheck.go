package echod

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/seccheck"
)

// newSecurityCheckCmd is the read-only on-device kernel hardening and eMMC-wear verification tool
// (`techo5 tools security-check`, docs/security.md and docs/mainline-plan.md). boot.sh also calls
// it with --settle-gate --require-mainline before committing a mainline trial kernel or slot that
// ships a board baseline.
func newSecurityCheckCmd() *cobra.Command {
	var (
		baselinePath   string
		expectedSHA256 string
		rootDir        string
		boardName      string
		settleGate     bool
		requireMain    bool
		requireWPA3    bool
		jsonOut        bool
		hasBaseline    bool
	)

	c := &cobra.Command{
		Use:   "security-check",
		Short: "Verify running kernel hardening, sysctls, mounts, eMMC protections and open ports",
		Long: "Reads the running kernel configuration (/proc/config.gz), boot command line, sysctls,\n" +
			"/dev/mem restriction, filesystem and tmpfs mounts, swap/pstore flash safety, world-writable\n" +
			"kernel nodes, listening ports and Wi-Fi security against the board baseline without changing\n" +
			"any state or writing to flash. Exits non-zero if any check fails.",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if hasBaseline {
				// boot.sh asks before gating a trial: exit 0 only if this board's baseline ships.
				if seccheck.HasBaseline(seccheck.Env{Root: rootDir, Board: boardName, BaselinePath: baselinePath}) {
					return nil
				}
				// Exit 3 is "no baseline for this board", the one answer that turns boot.sh's gate
				// off; any other failure (a crash included) keeps it on.
				fmt.Fprintln(cmd.ErrOrStderr(), "no hardening baseline for this board")
				exitNoBaseline()
				return nil
			}
			sshOn, ap2On := savedSecurityFlags(rootDir)
			if os.Getenv("SECURITY_CHECK_GATE") == "1" {
				settleGate = true
				requireMain = true
			}
			env := seccheck.Env{
				Root:                 rootDir,
				Board:                boardName,
				OnAndroid:            layout.OnAndroid(),
				SSHEnabled:           sshOn,
				AirPlay2Active:       ap2On,
				BaselinePath:         baselinePath,
				ExpectedConfigSHA256: expectedSHA256,
				SettleGate:           settleGate,
				RequireMainline:      requireMain,
				RequireWPA3:          requireWPA3,
			}
			rep := seccheck.Run(cmd.Context(), env)
			out := cmd.OutOrStdout()
			if jsonOut {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				if err := enc.Encode(rep); err != nil {
					return err
				}
			} else {
				fmt.Fprint(out, rep.FormatText())
			}
			if !rep.Passed() {
				return errors.New("security-check failed: " + strings.Join(rep.FailedIDs(), ", "))
			}
			return nil
		},
	}

	c.Flags().StringVar(&baselinePath, "baseline", "", "board hardening baseline JSON path (auto-discovered when empty)")
	c.Flags().StringVar(&expectedSHA256, "expected-config-sha256", "", "expected /proc/config.gz SHA-256 hex or .sha256 file")
	c.Flags().StringVar(&rootDir, "root", "/", "root directory to inspect")
	c.Flags().StringVar(&boardName, "board", "", "override detected board name")
	c.Flags().BoolVar(&settleGate, "settle-gate", false, "run as the mainline trial-boot settle gate (requires >= 6.x kernel and shipped board baseline)")
	c.Flags().BoolVar(&requireMain, "require-mainline", false, "require /proc/config.gz and mainline hardening baseline")
	c.Flags().BoolVar(&requireWPA3, "require-wpa3", false, "require active WPA3-SAE Wi-Fi association")
	c.Flags().BoolVar(&jsonOut, "json", false, "emit report as JSON")
	c.Flags().BoolVar(&hasBaseline, "has-baseline", false, "only say (exit status) whether this board's hardening baseline ships")
	return c
}

// savedSecurityFlags reads whether SSH and AirPlay 2 are enabled, using config.Get() on the live
// root "/" and checking layout.StateDir, data/misc/techo5, and data/misc/echolocal under --root.
func savedSecurityFlags(root string) (sshEnabled, airPlay2Active bool) {
	cleanRoot := filepath.Clean(root)
	if root == "" || cleanRoot == "/" {
		cfg := config.Get()
		_, err := os.Stat("/run/techo5-airplay2-jump")
		return cfg.Security.SSH, cfg.Streaming.AirPlay && !cfg.Streaming.AirPlayClassic && err == nil
	}
	var state struct {
		Security struct {
			SSH bool `json:"ssh"`
		} `json:"security"`
		Streaming struct {
			AirPlay        bool `json:"airplay"`
			AirPlayClassic bool `json:"airplay_classic"`
		} `json:"streaming"`
	}
	candidates := []string{
		filepath.Join(cleanRoot, strings.TrimPrefix(layout.StateDir, "/"), "state.json"),
		filepath.Join(cleanRoot, "data/misc/techo5/state.json"),
		filepath.Join(cleanRoot, "data/misc/echolocal/state.json"),
	}
	for _, p := range candidates {
		if b, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(b, &state)
			break
		}
	}
	_, err := os.Stat(filepath.Join(cleanRoot, "run/techo5-airplay2-jump"))
	return state.Security.SSH, state.Streaming.AirPlay && !state.Streaming.AirPlayClassic && err == nil
}

// noBaselineExit is security-check --has-baseline's exit status for "no baseline for this board".
const noBaselineExit = 3

// exitNoBaseline ends the process with noBaselineExit; a test puts a stand-in here.
var exitNoBaseline = func() { os.Exit(noBaselineExit) }
