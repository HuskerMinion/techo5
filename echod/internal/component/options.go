package component

import (
	"slices"
	"sync"

	esphome "github.com/ygelfand/go-esphome-device"
)

// Options keeps the options of a select whose list changes while the device runs (the players to
// follow, the weather sources, the dashboards). A new list goes into the select at once, through the
// library's locked SetOptions, and is offered to the device's own lists, which read Get, at once too.
// Home Assistant is told a select's options once, as it connects: a connection already up keeps the
// list it was given until the next one.
type Options struct {
	sel *esphome.Select

	mu  sync.Mutex
	now []string
}

// dynamicOptions maps a Select to its Options wrapper so callers such as feature/share can read its
// current options without racing SetOptions (#839).
var dynamicOptions sync.Map

// NewOptions keeps sel's options from now on; nothing else is to write sel.Options.
func NewOptions(sel *esphome.Select) *Options {
	o := &Options{sel: sel, now: sel.Options}
	if sel != nil {
		dynamicOptions.Store(sel, o)
	}
	return o
}

// OptionsOf returns sel's offered options safely whether sel is static or managed by Options.
func OptionsOf(sel *esphome.Select) []string {
	if sel == nil {
		return nil
	}
	if v, ok := dynamicOptions.Load(sel); ok {
		return v.(*Options).Get()
	}
	return sel.Options
}

// SetOptionsOf updates sel's offered options through its Options wrapper, registering one if needed.
func SetOptionsOf(sel *esphome.Select, opts []string) {
	if sel == nil {
		return
	}
	v, ok := dynamicOptions.Load(sel)
	if !ok {
		v, _ = dynamicOptions.LoadOrStore(sel, &Options{sel: sel, now: sel.Options})
	}
	v.(*Options).Restore(opts)
}

// Get is the options offered now. The slice is shared: it is not to be changed.
func (o *Options) Get() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.now
}

// Set offers opts from now on (to Home Assistant from its next connection), and says whether they
// differ from those offered before. opts is kept as it is, so it is not to be changed afterward.
func (o *Options) Set(opts []string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if slices.Equal(opts, o.now) {
		return false
	}
	o.now = opts
	o.sel.SetOptions(opts)
	return true
}

// Restore puts opts in the select, changed or not (Restorer.Restore).
func (o *Options) Restore(opts []string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.now = opts
	o.sel.SetOptions(opts)
}

// Select is the select whose options o manages.
func (o *Options) Select() *esphome.Select { return o.sel }
