package component

import (
	"log/slog"
	"slices"
	"strings"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
)

// Wiring a Home Assistant select to a setting, which several features do the same way: one to a
// closed set of values, one to the catalog of ring animations.

// Bind wires a select to an enumerated setting: the options are the values' labels, and choosing one
// applies it and stores whatever the device settled on.
//
// apply returns what it settled on, so a value this build cannot do falls back visibly rather than
// leaving Home Assistant showing something that is not running.
func Bind[T config.Labeled](sel *esphome.Select, values []T, apply func(T) T, save func(T) error) {
	sel.Options = config.Labels(values)

	sel.OnCommand = func(label string) {
		want, ok := config.ByLabel(values, label)
		if !ok {
			slog.Warn("unknown option", "setting", sel.ObjectID, "value", label)
			return
		}

		settled := apply(want)
		sel.Set(settled.Label())
		if err := save(settled); err != nil {
			slog.Error("saving a setting failed", "setting", sel.ObjectID, "err", err)
		}
		slog.Info("setting changed", "setting", sel.ObjectID, "using", settled)
	}
}

// Restore applies a saved value and publishes what the device settled on, which is not always the
// same thing.
func Restore[T config.Labeled](sel *esphome.Select, saved T, apply func(T) T) {
	settled := apply(saved)
	sel.Set(settled.Label())
	slog.Info("restored", "what", sel.ObjectID, "using", settled, "asked", saved)
}

// EffectNone is the way out of an effect list: an animation that cannot be turned off is a ring that
// cannot be made to hold still.
const EffectNone = "None"

// Add-on looks (hardware/led look.go): an effect list of a turn may offer an add-on's look, stored as
// LookPrefix and its id and shown by the add-on's name. LookLabel is the name a stored look is offered
// by, and LookValue the look an offered name stands for; both are set where looks are known
// (hardware/led), and nil where there are none.
var (
	LookLabel func(value string) (string, bool)
	LookValue func(label string) (string, bool)
)

// LookPrefix starts a stored add-on look: "addon:<id>".
const LookPrefix = "addon:"

// settleLook settles a stored look or an offered look's name: a stored look is kept whether or not its
// add-on is known yet (the add-ons load after the settings, and a look whose add-on is not running plays
// the default effect), shown by its name when known and fallback otherwise.
func settleLook(sel *esphome.Select, name, fallback string) (string, bool) {
	if strings.HasPrefix(name, LookPrefix) {
		label := fallback
		if LookLabel != nil {
			if l, ok := LookLabel(name); ok {
				label = l
			}
		}
		sel.Set(label)
		return name, true
	}
	if LookValue != nil && slices.Contains(OptionsOf(sel), name) {
		if v, ok := LookValue(name); ok {
			sel.Set(name)
			return v, true
		}
	}
	return "", false
}

// SettleEffect puts a name on a select and reports what it settled on, empty for None.
//
// A name this build does not have — stored by one that did, or hand-edited — settles to None rather
// than being offered: unsettled, it reaches RunEffect, fails, and leaves the ring dark for as long
// as whatever wanted it holds the claim.
func SettleEffect(sel *esphome.Select, name string) string {
	if name == "" {
		name = EffectNone
	}
	if v, ok := settleLook(sel, name, EffectNone); ok {
		return v
	}
	if !slices.Contains(OptionsOf(sel), name) {
		slog.Warn("no such effect, showing nothing instead", "setting", sel.ObjectID, "effect", name)
		name = EffectNone
	}

	sel.Set(name)
	if name == EffectNone {
		return ""
	}
	return name
}

// EffectSaved fires after a ring effect was chosen and saved.
var EffectSaved hook.Hook[struct{}]

// BindEffect offers the catalog on a select and saves what is chosen. apply is for a choice
// something has to be told about as it happens, such as the room reaction, which holds a claim; it
// is nil for the rest, where whoever shows the animation looks the name up when the moment comes.
func BindEffect(sel *esphome.Select, choices []string, apply func(string), save func(string) error) {
	sel.Options = append([]string{EffectNone}, choices...)

	sel.OnCommand = func(chosen string) {
		settled := SettleEffect(sel, chosen)
		if apply != nil {
			apply(settled)
		}
		if err := save(settled); err != nil {
			slog.Error("saving a setting failed", "setting", sel.ObjectID, "err", err)
		}
		EffectSaved.Emit(struct{}{})
		slog.Info("setting changed", "setting", sel.ObjectID, "using", sel.Get())
	}
}

// RestoreEffect puts a saved name back, correcting one this build does not have.
//
// A correction is written back, because what reads these when the moment comes is the setting rather
// than the select — a failure indication has no way to reach the entity. Leaving the two disagreeing
// is how a stored name that cannot run keeps being tried.
func RestoreEffect(sel *esphome.Select, saved string, apply func(string), save func(string) error) {
	settled := SettleEffect(sel, saved)
	if apply != nil {
		apply(settled)
	}
	if settled != saved {
		if err := save(settled); err != nil {
			slog.Error("saving a corrected setting failed", "setting", sel.ObjectID, "err", err)
		}
	}
	slog.Info("restored", "what", sel.ObjectID, "using", sel.Get())
}

// EffectDefault leaves a setting to whatever it would have been. It sits above None, which is a
// choice of its own: an override nobody set and one set to show nothing are different answers.
const EffectDefault = "Default"

// BindOverride offers the catalog with Default ahead of None, for a setting that overrides
// something else. Default is stored empty, so an override nobody touched stays out of the way.
func BindOverride(sel *esphome.Select, choices []string, save func(string) error) {
	sel.Options = append([]string{EffectDefault, EffectNone}, choices...)

	sel.OnCommand = func(chosen string) {
		settled := SettleOverride(sel, chosen)
		if err := save(settled); err != nil {
			slog.Error("saving a setting failed", "setting", sel.ObjectID, "err", err)
		}
		EffectSaved.Emit(struct{}{})
		slog.Info("setting changed", "setting", sel.ObjectID, "using", sel.Get())
	}
}

// SettleOverride puts a name on an override select and reports what to store: empty for Default,
// and the name itself for None or an effect. A name this build does not have settles to Default.
func SettleOverride(sel *esphome.Select, name string) string {
	if name == "" {
		name = EffectDefault
	}
	if v, ok := settleLook(sel, name, EffectDefault); ok {
		return v
	}
	if !slices.Contains(OptionsOf(sel), name) {
		slog.Warn("no such effect, leaving it at the default", "setting", sel.ObjectID, "effect", name)
		name = EffectDefault
	}

	sel.Set(name)
	if name == EffectDefault {
		return ""
	}
	return name
}

// RestoreOverride puts a saved override back, correcting one this build does not have.
func RestoreOverride(sel *esphome.Select, saved string, save func(string) error) {
	settled := SettleOverride(sel, saved)
	if settled != saved {
		if err := save(settled); err != nil {
			slog.Error("saving a corrected setting failed", "setting", sel.ObjectID, "err", err)
		}
	}
	slog.Info("restored", "what", sel.ObjectID, "using", sel.Get())
}

// ChosenEffect is what a select settled on, empty when it says None.
func ChosenEffect(sel *esphome.Select) string {
	if name := sel.Get(); name != EffectNone {
		return name
	}
	return ""
}
