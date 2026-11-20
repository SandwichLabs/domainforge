//go:build !js

package tui

import (
	"charm.land/bubbles/v2/key"
)

// keymap is the global keymap (the UX brief's). The same verbs mean the
// same thing in every workspace; the help overlay's Everywhere and Domain
// sections are built from these bindings' help text, while each footer
// writes its own hints (hints, and each workspace's *Hints).
type keymap struct {
	Up, Down, Top, Bottom              key.Binding
	NextPanel, PrevPanel, Panel        key.Binding
	Open, Back                         key.Binding
	PrevTab, NextTab                   key.Binding
	PrevWorkspace, NextWorkspace, GoTo key.Binding
	Toggle, Filter                     key.Binding
	New, Edit, Editor                  key.Binding
	Delete, Rename, Duplicate, Copy    key.Binding
	Move, Link, Custom, Schema         key.Binding
	Undo, Redo, Palette                key.Binding
	Problems, Log, Screen, Help, Quit  key.Binding
	Reload, Lifecycle, Trace, Suspend  key.Binding
}

// newKeymap builds the keymap; its help text uses g's arrows.
func newKeymap(g glyphs) keymap {
	b := func(help, desc string, keys ...string) key.Binding {
		return key.NewBinding(key.WithKeys(keys...), key.WithHelp(help, desc))
	}
	return keymap{
		Up:            b("k/"+g.upKey, "up", "k", "up"),
		Down:          b("j/"+g.downKey, "down", "j", "down"),
		Top:           b("<", "top", "<", "home"),
		Bottom:        b(">", "bottom", ">", "end"),
		NextPanel:     b("tab", "next panel", "tab"),
		PrevPanel:     b("shift+tab", "previous panel", "shift+tab"),
		Panel:         b("1-4", "focus panel", "1", "2", "3", "4"),
		Open:          b("enter", "open", "enter", "l", "right"),
		Back:          b("esc", "back", "esc", "h", "left"),
		PrevTab:       b("[", "previous tab", "["),
		NextTab:       b("]", "next tab", "]"),
		PrevWorkspace: b("{", "previous workspace", "{"),
		NextWorkspace: b("}", "next workspace", "}"),
		GoTo:          b("g", "go-to", "g"),
		Toggle:        b("space", "toggle", "space"),
		Filter:        b("/", "filter", "/"),
		New:           b("n", "new", "n"),
		Edit:          b("e", "edit", "e"),
		Editor:        b("E", "$EDITOR", "E"),
		Delete:        b("d", "delete", "d"),
		Rename:        b("r", "rename", "r"),
		Duplicate:     b("D", "duplicate", "D"),
		Copy:          b("y", "copy ref", "y"),
		Move:          b("m", "move", "m"),
		Link:          b("L", "link req", "L"),
		Custom:        b(".", "mark custom", "."),
		Schema:        b("s", "find schema type", "s"),
		Undo:          b("u", "undo", "u"),
		Redo:          b("ctrl+r", "redo", "ctrl+r"),
		Palette:       b(":", "palette", ":", "ctrl+p"),
		Problems:      b("!", "problems", "!"),
		Log:           b("@", "command log", "@"),
		Screen:        b("+", "screen mode", "+"),
		Help:          b("?", "help", "?"),
		Quit:          b("q", "quit", "q", "ctrl+c"),
		Reload:        b("R", "reload", "R"),
		Suspend:       b("ctrl+z", "suspend", "ctrl+z"),
		Lifecycle:     b("f", "lifecycle in Flows (none yet: its Lifecycle tab)", "f"),
		Trace:         b("t", "trace", "t"),
	}
}

// globalHelp is the help overlay's first section.
func (k keymap) globalHelp() []key.Binding {
	return []key.Binding{
		k.Down, k.Up, k.Top, k.Bottom, k.NextPanel, k.PrevPanel, k.Panel, k.Open, k.Back,
		k.PrevTab, k.NextTab, k.PrevWorkspace, k.NextWorkspace, k.GoTo, k.Filter,
		k.Palette, k.Problems, k.Undo, k.Redo, k.Log, k.Screen, k.Reload, k.Suspend, k.Help, k.Quit,
	}
}

// domainHelp is the Domain workspace's verbs.
func (k keymap) domainHelp() []key.Binding {
	return []key.Binding{
		k.New, k.Edit, k.Editor, k.Delete, k.Rename, k.Copy, k.Move, k.Link, k.Schema,
		k.Custom, k.Toggle, k.Lifecycle, k.Trace,
	}
}

// laterHelp are keys of the brief that arrive in later slices; pressing
// one says so.
func (k keymap) laterHelp() []key.Binding {
	return []key.Binding{k.Duplicate}
}
