package cli

// The help screens and usage errors (docs/contract.md, Help and usage
// errors): the CLI renders its usage and flag lists itself, so a boolean
// reads --dry-run, never pflag's --dry-run[=true|false], and a usage error
// names the failing command's own --help with what was probably meant.

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// patchAnnotation marks a pointer boolean's flag (an edit's patch, set only
// if given): help shows it as --required[=false], since =false clears.
const patchAnnotation = "domainforge_patch"

// markPatch marks the flag name of cmd as a patch boolean.
func markPatch(cmd *cobra.Command, name string) {
	_ = cmd.Flags().SetAnnotation(name, patchAnnotation, []string{"true"})
}

// usageText is cobra's default usage template, with the flag lists
// rendered by flagUsages.
func usageText(c *cobra.Command) string {
	var b strings.Builder
	b.WriteString("Usage:")
	if c.Runnable() {
		b.WriteString("\n  " + c.UseLine())
	}
	if c.HasAvailableSubCommands() {
		b.WriteString("\n  " + c.CommandPath() + " [command]")
	}
	if c.HasExample() {
		b.WriteString("\n\nExamples:\n" + c.Example)
	}
	if c.HasAvailableSubCommands() {
		b.WriteString("\n\nAvailable Commands:")
		for _, sub := range c.Commands() {
			if sub.IsAvailableCommand() || sub.Name() == "help" {
				fmt.Fprintf(&b, "\n  %-*s %s", sub.NamePadding(), sub.Name(), sub.Short)
			}
		}
	}
	if c.HasAvailableLocalFlags() {
		b.WriteString("\n\nFlags:\n" + strings.TrimRight(flagUsages(c.LocalFlags()), " \n"))
	}
	if c.HasAvailableInheritedFlags() {
		b.WriteString("\n\nGlobal Flags:\n" + strings.TrimRight(flagUsages(c.InheritedFlags()), " \n"))
	}
	if c.HasAvailableSubCommands() {
		b.WriteString("\n\nUse \"" + c.CommandPath() + " [command] --help\" for more information about a command.")
	}
	b.WriteString("\n")
	return b.String()
}

// flagUsages lists fs's visible flags as pflag does, aligned, except that
// a boolean has no [=true|false] and a patch boolean reads [=false].
func flagUsages(fs *pflag.FlagSet) string {
	type row struct{ head, usage string }
	var rows []row
	width := 0
	fs.VisitAll(func(f *pflag.Flag) {
		if f.Hidden {
			return
		}
		head := "      --" + f.Name
		if f.Shorthand != "" && f.ShorthandDeprecated == "" {
			head = "  -" + f.Shorthand + ", --" + f.Name
		}
		varname, usage := pflag.UnquoteUsage(f)
		switch {
		case f.Value.Type() == "bool":
			if _, ok := f.Annotations[patchAnnotation]; ok {
				head += "[=false]"
			}
		case varname != "":
			head += " " + varname
		}
		switch f.DefValue {
		case "", "false", "0", "[]", "<nil>":
		default:
			if f.Value.Type() == "string" {
				usage += fmt.Sprintf(" (default %q)", f.DefValue)
			} else {
				usage += " (default " + f.DefValue + ")"
			}
		}
		width = max(width, len(head))
		rows = append(rows, row{head, usage})
	})
	var b strings.Builder
	for _, r := range rows {
		fmt.Fprintf(&b, "%-*s   %s\n", width, r.head, r.usage)
	}
	return b.String()
}

// helpHint is the hint of a usage error on cmd: its own --help.
func helpHint(cmd *cobra.Command) string { return cmd.CommandPath() + " --help" }

var unknownFlag = regexp.MustCompile(`^unknown flag: --([^ =]+)`)

// flagError is a flag parse error on cmd as a usage error: an unknown flag
// says the flag probably meant, and the hint is cmd's own --help.
func flagError(cmd *cobra.Command, err error) error {
	msg := oneLine(err.Error())
	if m := unknownFlag.FindStringSubmatch(msg); m != nil {
		var names []string
		visit := func(f *pflag.Flag) {
			if !f.Hidden {
				names = append(names, f.Name)
			}
		}
		cmd.LocalFlags().VisitAll(visit)
		cmd.InheritedFlags().VisitAll(visit)
		path := strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" ")
		if was := renamedFlag(path, m[1]); was != "" {
			msg += " (did you mean " + was + "?)"
		} else if why := droppedFlags()[path][m[1]]; why != "" {
			msg += " (--" + m[1] + " is gone: " + why + ")"
		} else if near := nearestFlag(m[1], names); near != "" {
			msg += " (did you mean --" + near + "?)"
		}
	}
	return contract.Usage(errors.New(msg), helpHint(cmd))
}

// renamedFlags is each command's flags renamed or moved without an alias
// (CHANGELOG.md, Removed): the old name to the new, "--new" on the same
// command or "command --new" on another. It is for the usage error's
// suggestion only: the old flag still fails.
func renamedFlags() map[string]map[string]string {
	flowRun := func(f string) string { return "flow simulate --" + f }
	return map[string]map[string]string{
		"flow simulate":  {"object": "--instance-payload"},
		"apply":          {"check-unchanged": "--check"},
		"rule typecheck": {"expr": "--expression"},
		"machine simulate": {
			"instance-object": flowRun("instance-payload"), "payload": flowRun("payload"), "failure": flowRun("failure"),
			"failure-payload": flowRun("failure-payload"), "interrupt-at": flowRun("interrupt-at"),
			"expect": flowRun("expect"), "held": flowRun("held"), "check": flowRun("check"),
		},
	}
}

// droppedFlags is each command's flags removed with nothing to take their
// place, and why (docs/contract.md, Checks: the polarity rule).
func droppedFlags() map[string]map[string]string {
	gate := "it is a gate by default; --report gives exit 0"
	return map[string]map[string]string{
		"validate":     {"check": gate, "strict": gate},
		"object check": {"check": gate},
		"gen run":      {"dry-run": "gen run is a dry run unless --write"},
	}
}

// renamedCommands is each command renamed without an alias, the old path
// to the new (CHANGELOG.md): for the usage error's suggestion only.
func renamedCommands() map[string]string {
	return map[string]string{
		"gen diff":        "gen run",
		"rule report":     "rule test --report",
		"rule check":      "rule typecheck",
		"object field mv": "object field reorder",
	}
}

// renamedFlag is what the flag name of the command at path is now, or "".
func renamedFlag(path, name string) string { return renamedFlags()[path][name] }

// argsError is an argument validator's error on cmd as a usage error. Under
// a group (or the root), an argument is an unknown command: the message
// says the verb probably meant and the hint is that command's --help. On a
// command, it is a count: the message says what the command takes.
func argsError(cmd *cobra.Command, args []string, err error) error {
	if cmd.HasSubCommands() && len(args) > 0 {
		msg := fmt.Sprintf("unknown command %q for %q", args[0], cmd.CommandPath())
		hint := helpHint(cmd)
		old := strings.TrimSpace(strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()) + " " + args[0])
		if now, ok := renamedCommands()[old]; ok {
			msg += fmt.Sprintf(" (renamed: %s is %s)", old, now)
			path, _, _ := strings.Cut(now, " --")
			return contract.Usage(errors.New(msg), cmd.Root().Name()+" "+path+" --help")
		}
		if cmd.SuggestionsMinimumDistance <= 0 {
			cmd.SuggestionsMinimumDistance = 2 // cobra's default, which only its own Find sets
		}
		if s := cmd.SuggestionsFor(args[0]); len(s) > 0 {
			msg += " (did you mean " + s[0] + "?)"
			hint = cmd.CommandPath() + " " + s[0] + " --help"
		}
		return contract.Usage(errors.New(msg), hint)
	}
	takes := strings.TrimSpace(strings.TrimPrefix(cmd.Use, cmd.Name()))
	if takes == "" {
		takes = "no arguments"
	}
	got := "none"
	if len(args) > 0 {
		got = fmt.Sprint(len(args))
	}
	path := strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" ")
	if err != nil && takes == "no arguments" && len(args) == 0 {
		return contract.Usage(errors.New(oneLine(err.Error())), helpHint(cmd))
	}
	return contract.Usage(fmt.Errorf("%s takes %s: got %s", path, takes, got), helpHint(cmd))
}

// nearestFlag is the flag name probably meant by typed: the one flag it is
// a prefix of (--exp for --expect), else model.Nearest's.
func nearestFlag(typed string, names []string) string {
	var prefixed []string
	for _, n := range names {
		if strings.HasPrefix(n, typed) {
			prefixed = append(prefixed, n)
		}
	}
	if len(prefixed) == 1 {
		return prefixed[0]
	}
	return model.Nearest(typed, names)
}

// oneLine keeps a cobra message's first line (its "Did you mean this?"
// list is replaced by the suggestion in the message).
func oneLine(s string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(first)
}
