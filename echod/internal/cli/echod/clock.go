package echod

import (
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/segclock"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

func newClockCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "clock",
		Short: "Drive the Echo Dot 4th gen with clock's LED readout directly",
		Long: "Writes the lp5036 frame driver's frame attribute: one value for each of 36 LED ids.\n" +
			"The running daemon draws the clock again at the next minute or change, so what is\n" +
			"written here lasts until then.",
	}

	var (
		path  string
		level int
	)
	c.PersistentFlags().StringVar(&path, "path", "",
		"frame attribute (default: the lp5036 frame device found under "+segclock.DevicesDir+")")
	c.PersistentFlags().IntVar(&level, "level", 0x60, "value of a lit LED, 1-255")

	clock := func() (*segclock.Clock, byte, error) {
		if level < 1 || level > 255 {
			return nil, 0, fmt.Errorf("level must be 1-255, got %d", level)
		}
		if path != "" {
			return segclock.New(path), byte(level), nil
		}
		if found := segclock.Find(); found != nil {
			return found, byte(level), nil
		}
		return nil, 0, segclock.ErrNone
	}

	var timerDot, alarmDot bool
	show := &cobra.Command{
		Use:   "show <text>",
		Short: "Show up to four characters (digits, '-' or ' '), with a ':' for the colon: 12:34",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			text, colon := args[0], strings.Contains(args[0], ":")
			text = strings.Replace(text, ":", "", 1)
			if err := segclock.Check(text); err != nil {
				return err
			}
			r, lvl, err := clock()
			if err != nil {
				return err
			}
			face := segclock.Face{Text: text, Colon: colon, Timer: timerDot, Alarm: alarmDot, Weekday: -1, WeatherIcon: -1, WeatherIcon2: -1, PM: -1}
			if r.Matrix() || layout.Iris() {
				return r.ShowFace(face, lvl)
			}
			return r.Show(face.Frame(lvl))
		},
	}
	show.Flags().BoolVar(&timerDot, "timer", false, "light the timer dot (the upper one at the right)")
	show.Flags().BoolVar(&alarmDot, "alarm", false, "light the alarm dot (the lower one at the right)")

	walk := &cobra.Command{
		Use:   "walk",
		Short: "Light one LED id at a time to map ids to segments",
		Long: "Prints the LED id and waits for Enter before going on, so which segment, dot or\n" +
			"nothing each of the 36 ids lights can be written down.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, lvl, err := clock()
			if err != nil {
				return err
			}
			for id := range segclock.LEDs {
				var f segclock.Frame
				f[id] = lvl
				if err := r.Show(f); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "LED id %d lit - press Enter for next\n", id)
				var discard string
				_, _ = fmt.Fscanln(cmd.InOrStdin(), &discard)
			}
			return r.Off()
		},
	}

	set := &cobra.Command{
		Use:   "set <72-hex-chars>",
		Short: "Write a raw 36-byte frame",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			b, err := hex.DecodeString(strings.TrimSpace(args[0]))
			if err != nil {
				return err
			}
			if len(b) != segclock.LEDs {
				return fmt.Errorf("a frame is %d bytes, got %d", segclock.LEDs, len(b))
			}
			r, _, err := clock()
			if err != nil {
				return err
			}
			return r.Show(segclock.Frame(b))
		},
	}

	off := &cobra.Command{
		Use:   "off",
		Short: "Darken the readout",
		RunE: func(*cobra.Command, []string) error {
			r, _, err := clock()
			if err != nil {
				return err
			}
			return r.Off()
		},
	}

	c.AddCommand(show, walk, set, off)
	return c
}
