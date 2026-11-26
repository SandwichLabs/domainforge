package gen

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Target names.
const (
	TargetOpenAPI    = "openapi"
	TargetJSONSchema = "jsonschema"
	TargetTLA        = "tla"
	TargetDocs       = "docs"
	TargetEval       = "eval"
)

// ManifestFile records every file the generators wrote, with its hash, so a
// run knows which files it owns (and may replace or remove) and which were
// edited by hand since.
const ManifestFile = "gen/.manifest"

// Setting is one setting a target takes.
type Setting struct {
	Key    string
	Doc    string
	Values []string // the values it may take; nil: free text, checked by check
	// def is the default, from the project (a URL from its namespace, say).
	def   func(p *model.Project) string
	check func(v string) error
	path  bool // the output: a path inside the project (checkOutput)
	url   bool // a URL (checkURL, checkBaseURI)
}

// Kinds of setting value: how gen set types and checks one, and how the
// TUI edits it.
const (
	KindBool   = "bool"   // true or false, written as a YAML boolean
	KindEnum   = "enum"   // one of Values
	KindString = "string" // free text, checked by the setting
	KindURL    = "url"    // an http(s) URL, checked by the setting
	KindPath   = "path"   // the output: a clean relative path inside the project
)

// Caps on a value gen set takes: a path (the output) at most MaxPath bytes
// with each segment at most MaxSegment (what file systems take), any
// other value at most MaxValue.
const (
	MaxPath    = model.MaxPath
	MaxSegment = model.MaxSegment
	MaxValue   = 1024
)

// Kind is how the setting's value is typed.
func (s Setting) Kind() string {
	switch {
	case s.path:
		return KindPath
	case s.url:
		return KindURL
	case slices.Equal(s.Values, []string{"false", "true"}):
		return KindBool
	case s.Values != nil:
		return KindEnum
	}
	return KindString
}

// Default is the setting's value when nothing sets it.
func (s Setting) Default(p *model.Project) string { return s.def(p) }

func fixed(v string) func(*model.Project) string { return func(*model.Project) string { return v } }

// Target is one generator: what it is called, where it writes by default,
// and its settings. AsyncAPI and docs targets are added here.
type Target struct {
	Name          string
	Summary       string
	DefaultOutput string
	// Dir is set when the output is a directory of files (one per object)
	// rather than one file.
	Dir bool
	// Exts are the extensions of the files a Dir target writes directly
	// in its output directory (default .json): what a manifest entry of
	// it may name, and what a run may remove there.
	Exts []string
	// Subdirs are the subdirectories of its output a Dir target also
	// writes files in (eval's go/), each with the same extensions.
	Subdirs []string
	// Off is set for a target gen all skips unless domainforge.yaml
	// enables it (gen enable): enabled is false by default.
	Off      bool
	Settings []Setting
	// relate checks the settings together (int_min <= int_max): the key
	// at fault and why, or "".
	relate   func(get func(string) string) (key, msg string)
	generate func(g *generator, cfg *Config) []*File
}

// Extensions are the extensions of the files t writes in its directory.
func (t *Target) Extensions() []string {
	if len(t.Exts) > 0 {
		return t.Exts
	}
	return []string{".json"}
}

// EnabledByDefault reports whether gen all runs t when domainforge.yaml
// does not say.
func (t *Target) EnabledByDefault() bool { return !t.Off }

// OutputKey is the key gen set and gen unset take for a target's output.
const OutputKey = "output"

// Keys are the keys gen set and gen unset take for t, each with its kind
// and default: the output, then the target's settings. enabled is not
// one: gen enable and gen disable set it.
func (t *Target) Keys() []Setting {
	out := Setting{Key: OutputKey, Doc: "where it writes, relative to the project (default " + t.DefaultOutput + ")",
		def: fixed(t.DefaultOutput), path: true}
	return append([]Setting{out}, t.Settings...)
}

// Key returns t's key (Keys), or false.
func (t *Target) Key(key string) (Setting, bool) {
	for _, s := range t.Keys() {
		if s.Key == key {
			return s, true
		}
	}
	return Setting{}, false
}

// KeyNames lists t's keys (Keys), comma-separated.
func (t *Target) KeyNames() string {
	var ks []string
	for _, s := range t.Keys() {
		ks = append(ks, s.Key)
	}
	return strings.Join(ks, ", ")
}

// Check checks v as the value of t's key (output or a setting) as Resolve
// does, and more strictly, as gen set takes it: "" when it is valid, else
// a message saying why not. Resolve still decides with the other targets
// (two outputs must not overlap). A value over its cap is not echoed.
func (t *Target) Check(key, v string) string {
	s, ok := t.Key(key)
	if !ok {
		return fmt.Sprintf("%s has no setting %s; its settings: %s", t.Name, Quoted(key), t.KeyNames())
	}
	what := fmt.Sprintf("%s setting %s", t.Name, s.Key)
	if s.path {
		what = t.Name + " output"
	}
	switch {
	case v == "":
		return what + " cannot be empty"
	case len(v) > MaxValue:
		return fmt.Sprintf("%s is at most %d bytes; this one has %d", what, MaxValue, len(v))
	case !utf8.ValidString(v) || strings.ContainsFunc(v, model.HiddenRune):
		return what + " has control characters, a byte order mark or bidirectional controls, or is not UTF-8"
	}
	if s.path {
		if msg := t.checkOutput(v); msg != "" {
			return fmt.Sprintf("%s %s %s", what, Quoted(v), msg)
		}
		return ""
	}
	if msg := checkSetting(s, v); msg != "" {
		return what + " " + msg
	}
	return ""
}

// MaxSettingKeys caps the keys a target's settings: may have; MaxEcho the
// bytes of a value an error message repeats; MaxText the bytes of a short
// text setting (checkText: api_version).
const (
	MaxSettingKeys = 64
	MaxEcho        = 64
	MaxText        = 64
)

// Quoted is v as a message repeats it: quoted (escapes shown), cut at
// MaxEcho bytes with an ellipsis.
func Quoted(v string) string {
	if len(v) <= MaxEcho {
		return strconv.Quote(v)
	}
	cut := MaxEcho
	for cut > 0 && !utf8.RuneStart(v[cut]) {
		cut--
	}
	q := strconv.Quote(v[:cut])
	return q[:len(q)-1] + "…\""
}

// Targets lists every target, in the order they run.
func Targets() []*Target {
	return []*Target{
		{
			Name: TargetOpenAPI, Summary: "OpenAPI 3.1: schemas, and paths for every aggregate root",
			DefaultOutput: "gen/openapi.yaml",
			Settings: append([]Setting{
				{Key: "version", Doc: "the OpenAPI version written in openapi:", Values: []string{"3.1.0", "3.1.1"}, def: fixed("3.1.0")},
				{Key: "api_version", Doc: "info.version: the API's own version", def: fixed("0.1.0"), check: checkText},
				{Key: "server", Doc: "servers[0].url (default https:// and the namespace reversed: checkout.example.com)", def: defaultServer, check: checkURL, url: true},
				{Key: "path_style", Doc: "how path segments are written: kebab (order-lines) or snake (order_lines)", Values: []string{"kebab", "snake"}, def: fixed("kebab")},
				{Key: "errors", Doc: "error responses: problem, RFC 9457 problem details as application/problem+json", Values: []string{"problem"}, def: fixed("problem")},
				{Key: "pagination", Doc: "how list operations page: cursor (cursor, limit; next_cursor) or offset (offset, limit; total)", Values: []string{"cursor", "offset"}, def: fixed("cursor")},
				{Key: "transitions", Doc: "how lifecycle transitions are exposed: actions (POST /orders/{id}/<command>) or patch (PATCH the status field)", Values: []string{"actions", "patch"}, def: fixed("actions")},
				{Key: "strict_responses", Doc: "response schemas with additionalProperties: false (true), or open so a server may add members such as links (false); request schemas are always closed", Values: []string{"false", "true"}, def: fixed("false")},
			}, schemaSettings...),
			generate: genOpenAPI,
		},
		{
			Name: TargetJSONSchema, Summary: "JSON Schema 2020-12: one file per object",
			DefaultOutput: "gen/schemas", Dir: true,
			Settings: append([]Setting{
				{Key: "base_uri", Doc: "the $id of each schema is this followed by its file name (default https:// and the namespace reversed, then /schemas/)", def: defaultBaseURI, check: checkBaseURI, url: true},
			}, schemaSettings...),
			generate: genJSONSchema,
		},
		tlaTarget(),
		docsTarget(),
		evalTarget(),
	}
}

// schemaSettings shape the schemas both targets write.
var schemaSettings = []Setting{
	{Key: "ids", Doc: "identity schemas (identity fields, ref fields, {id} parameters): model (from the identity field's type), uuid, ulid or opaque (a string)", Values: []string{"model", "uuid", "ulid", "opaque"}, def: fixed("model")},
	{Key: "decimal", Doc: "decimal fields: string (format decimal, with a pattern: exact, though min and max cannot be keywords) or number (format decimal: code generators read it as a float, which loses money)", Values: []string{"string", "number"}, def: fixed("string")},
	sourceKeysSetting,
}

// TargetNamed returns the target called name, or nil.
func TargetNamed(name string) *Target {
	for _, t := range Targets() {
		if t.Name == name {
			return t
		}
	}
	return nil
}

// TargetNames lists the targets' names.
func TargetNames() []string {
	var out []string
	for _, t := range Targets() {
		out = append(out, t.Name)
	}
	return out
}

// Sources of a resolved value.
const (
	FromDefault = "default"
	FromProject = "project" // domainforge.yaml gen:
	FromFlag    = "flag"    // this run's options
)

// Value is a resolved setting.
type Value struct {
	Key    string `json:"key" jsonschema:"the setting"`
	Value  string `json:"value" jsonschema:"its value for this run"`
	Source string `json:"source" jsonschema:"where it came from: default, project (domainforge.yaml gen:) or flag (this run)"`
}

// Config is a target as configured for one run.
type Config struct {
	Target       *Target
	Enabled      bool
	Output       string
	OutputSource string
	Settings     []Value
	values       map[string]string
}

// Get returns a setting's value.
func (c *Config) Get(key string) string { return c.values[key] }

// Writes reports whether the target writes path where it is configured
// to: its output file, or a file with one of its extensions directly in
// its output directory.
func (c *Config) Writes(path string) bool {
	return writesTo([]*Config{c}, ManifestEntry{Path: path, Target: c.Target.Name})
}

// Idle reports whether the target is off unless enabled (tla) and is not
// enabled: nothing generates it but a run that names it.
func (c *Config) Idle() bool { return !c.Enabled && !c.Target.EnabledByDefault() }

// Override is what one run sets for a target, over domainforge.yaml.
type Override struct {
	Output string
	Set    map[string]string
}

// Codes of the generators (docs/contract.md).
const (
	CodeBadConfig     = "gen.bad_config"     // a gen: entry or a run option that is not valid (exit 2)
	CodeUnknownTarget = "gen.unknown_target" // no such target (exit 2)
)

// Resolve configures every target from the defaults, p's gen: section and
// the run's overrides, and checks the result: known targets and settings,
// values in their vocabularies, and output paths that stay inside the
// project, away from its model files and from each other. Problems are a
// *contract.Error, exit 2.
func Resolve(p *model.Project, overrides map[string]Override) ([]*Config, error) {
	r := &resolver{p: p}
	byName := map[string]*model.GenTarget{}
	for _, t := range p.Gen {
		byName[t.Name] = t
		if TargetNamed(t.Name) == nil {
			r.bad(CodeUnknownTarget, posLoc(t.Pos), fmt.Sprintf("gen: has an entry for %s, which is not a target; targets: %s",
				Quoted(t.Name), strings.Join(TargetNames(), ", ")))
		}
	}
	for name := range overrides {
		if TargetNamed(name) == nil {
			r.bad(CodeUnknownTarget, "", fmt.Sprintf("there is no target %s; targets: %s", Quoted(name), strings.Join(TargetNames(), ", ")))
		}
	}
	var out []*Config
	for _, t := range Targets() {
		out = append(out, r.target(t, byName[t.Name], overrides[t.Name]))
	}
	if len(r.probs) == 0 {
		// A target that is off unless enabled (tla) and is not, writes
		// nothing unless this run names it: it overlaps nothing.
		var writing []*Config
		for _, c := range out {
			if _, named := overrides[c.Target.Name]; c.Enabled || c.Target.EnabledByDefault() || named {
				writing = append(writing, c)
			}
		}
		r.probs = append(r.probs, overlaps(writing)...)
	}
	if len(r.probs) > 0 {
		return nil, contract.Problems(contract.ExitUsage, r.probs)
	}
	return out, nil
}

type resolver struct {
	p     *model.Project
	probs []contract.Problem
}

func (r *resolver) bad(code, loc, msg string) {
	r.probs = append(r.probs, contract.Problem{Code: code, Severity: contract.SeverityError, Message: msg, Location: loc,
		Hint: "domainforge gen targets"})
}

// target configures one target: its gen: entry (pt, nil when none) over
// the defaults, and the run's override over both.
func (r *resolver) target(t *Target, pt *model.GenTarget, ov Override) *Config {
	cfg := &Config{Target: t, Enabled: t.EnabledByDefault(), Output: t.DefaultOutput, OutputSource: FromDefault, values: map[string]string{}}
	loc := ""
	project := map[string]string{}
	if pt != nil {
		loc, project = posLoc(pt.Pos), pt.Settings
		if pt.Enabled != nil {
			cfg.Enabled = *pt.Enabled
		}
		if pt.Output != "" {
			cfg.Output, cfg.OutputSource = pt.Output, FromProject
		}
	}
	if ov.Output != "" {
		cfg.Output, cfg.OutputSource = ov.Output, FromFlag
	}
	if msg := t.checkOutput(cfg.Output); msg != "" {
		r.bad(CodeBadConfig, locFor(cfg.OutputSource, loc), fmt.Sprintf("%s output %s %s", t.Name, Quoted(cfg.Output), msg))
	}
	for _, s := range t.Settings {
		v, src := s.Default(r.p), FromDefault
		if pv, ok := project[s.Key]; ok {
			v, src = pv, FromProject
		}
		if fv, ok := ov.Set[s.Key]; ok {
			v, src = fv, FromFlag
		}
		if msg := checkSetting(s, v); msg != "" {
			r.bad(CodeBadConfig, locFor(src, loc), fmt.Sprintf("%s setting %s %s", t.Name, s.Key, msg))
			if s.check != nil && errors.Is(s.check(v), errHidden) {
				// gen targets fails the same way: say how to replace it.
				r.probs[len(r.probs)-1].Hint = "domainforge gen set " + t.Name + " " + s.Key + " <value> (domainforge gen settings shows it)"
			}
		}
		cfg.values[s.Key] = v
		cfg.Settings = append(cfg.Settings, Value{Key: s.Key, Value: v, Source: src})
	}
	if t.relate != nil && !slices.ContainsFunc(r.probs, func(p contract.Problem) bool { return strings.HasPrefix(p.Message, t.Name+" setting ") }) {
		if key, msg := t.relate(cfg.Get); msg != "" {
			src := FromDefault
			for _, v := range cfg.Settings {
				if v.Key == key {
					src = v.Source
				}
			}
			r.bad(CodeBadConfig, locFor(src, loc), fmt.Sprintf("%s setting %s %s", t.Name, key, msg))
		}
	}
	r.unknownKeys(t, project, FromProject, loc)
	r.unknownKeys(t, ov.Set, FromFlag, loc)
	return cfg
}

// unknownKeys refuses settings t does not have.
func (r *resolver) unknownKeys(t *Target, set map[string]string, src, loc string) {
	if len(set) > MaxSettingKeys {
		// One problem, not one per key: a hand-written (or hostile)
		// section with thousands of keys stays small to report.
		// No count in it: removing one of them must not read as a new
		// problem (gen unset compares messages).
		r.bad(CodeBadConfig, locFor(src, loc), fmt.Sprintf("%s has more than %d settings keys, most of them not its own; remove them (its settings: %s)",
			t.Name, MaxSettingKeys, settingKeys(t)))
		return
	}
	var keys []string
	for k := range set {
		if !slices.ContainsFunc(t.Settings, func(s Setting) bool { return s.Key == k }) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		r.bad(CodeBadConfig, locFor(src, loc), fmt.Sprintf("%s has no setting %s; its settings: %s", t.Name, Quoted(k), settingKeys(t)))
	}
}

func settingKeys(t *Target) string {
	var ks []string
	for _, s := range t.Settings {
		ks = append(ks, s.Key)
	}
	return strings.Join(ks, ", ")
}

func posLoc(pos model.Pos) string {
	if pos.Line > 0 {
		return pos.File + ":" + strconv.Itoa(pos.Line)
	}
	return pos.File
}

func locFor(src, loc string) string {
	if src == FromProject {
		return loc
	}
	return ""
}

func checkSetting(s Setting, v string) string {
	if s.Values != nil {
		if !slices.Contains(s.Values, v) {
			return fmt.Sprintf("is %s, not one of %s", Quoted(v), strings.Join(s.Values, ", "))
		}
		return ""
	}
	if s.check != nil {
		if err := s.check(v); err != nil {
			return fmt.Sprintf("is %s: %v", Quoted(v), err)
		}
	}
	return ""
}

// checkOutput is checkConfiguredOutput for t's output: a target that
// writes into subdirectories keeps room for the longest of them, so every
// file's path fits MaxPath.
func (t *Target) checkOutput(p string) string {
	if msg := checkConfiguredOutput(p, t.Dir); msg != "" {
		return msg
	}
	longest := 0
	for _, d := range t.Subdirs {
		longest = max(longest, len(d)+1)
	}
	if longest > 0 && len(p)+longest > MaxPath-MaxSegment-1 {
		return fmt.Sprintf("is longer than %d bytes (a directory with subdirectories: the files in them must fit %d)", MaxPath-MaxSegment-1-longest, MaxPath)
	}
	return ""
}

// checkConfiguredOutput is checkOutput for a configured output (gen set,
// a run's resolved settings): also never in glossary/ or requirements/,
// reserved for the dir layout. A manifest entry is vetted by checkOutput
// alone, so a manifest from before still reads.
func checkConfiguredOutput(p string, dir bool) string {
	if msg := checkOutput(p, dir); msg != "" {
		return msg
	}
	lp := strings.ToLower(p)
	for _, d := range []string{model.GlossaryDir, model.RequirementsDir} {
		if lp == d || strings.HasPrefix(lp, d+"/") {
			return "would be in " + d + "/, which is reserved for the glossary's or requirements' shards"
		}
	}
	return ""
}

// checkOutput keeps an output path inside the project and away from its
// model files: domainforge.yaml comes with whatever repository was cloned,
// so its gen: section must not be able to point a write anywhere else.
func checkOutput(p string, dir bool) string {
	// Of the rules every project path has (model.CleanRelPath), gen takes
	// the backslash and the leading /; its own clean-path rule covers the
	// segments, and p[1] == ':' a drive. It does not refuse a drive letter
	// further in or hidden characters here: gen set checks those first,
	// and refusing them in a manifest entry would drop the whole manifest
	// of a project that generated before (readManifest).
	fault := model.CleanRelPath(p, false)
	// Compared ignoring case: on macOS Contexts/ is contexts/.
	lp := strings.ToLower(p)
	segs := strings.Split(p, "/")
	switch {
	case p == "":
		return "is empty"
	case len(p) > MaxPath:
		return fmt.Sprintf("is longer than %d bytes", MaxPath)
	case dir && len(p) > MaxPath-MaxSegment-1:
		// Its files' paths (a name under it) must fit MaxPath too: the
		// manifest checks them as outputs.
		return fmt.Sprintf("is longer than %d bytes (a directory: the files in it must fit %d)", MaxPath-MaxSegment-1, MaxPath)
	case slices.ContainsFunc(segs, func(seg string) bool { return len(seg) > MaxSegment }):
		return fmt.Sprintf("has a name longer than %d bytes", MaxSegment)
	case slices.ContainsFunc(segs, func(seg string) bool { return strings.TrimSpace(seg) != seg }):
		return "has a name that starts or ends with a space"
	case fault.Has(model.PathBackslash) || fault.Has(model.PathAbsolute) || (len(p) > 1 && p[1] == ':'):
		return "must be a relative, slash-separated path"
	case path.Clean(p) != p || p == "." || p == ".." || strings.HasPrefix(p, "../"):
		return "must be a clean path inside the project (no .., no trailing /)"
	case lp == model.ProjectFile || lp == model.GlossaryFile || lp == model.RequirementsFile ||
		lp == model.ContextsDir || strings.HasPrefix(lp, model.ContextsDir+"/") ||
		lp == ManifestFile:
		return "would overwrite the model or the generators' manifest"
	case modelFileParent(lp):
		return "would be inside a model file"
	case slices.ContainsFunc(strings.Split(p, "/"), func(seg string) bool { return strings.HasPrefix(seg, ".") }):
		return "must not be or be in a hidden file or directory"
	case !dir && !slices.Contains([]string{".yaml", ".yml", ".json"}, path.Ext(lp)):
		return "must end in .yaml, .yml or .json"
	}
	return ""
}

// modelFileParent reports whether a directory on lp's way (lower case)
// is a model file: glossary.yaml/x.yaml can never be written.
func modelFileParent(lp string) bool {
	for d := path.Dir(lp); d != "." && d != "/"; d = path.Dir(d) {
		if d == model.ProjectFile || d == model.GlossaryFile || d == model.RequirementsFile || d == ManifestFile {
			return true
		}
	}
	return false
}

// overlaps refuses two targets writing into one place: a file inside
// another target's directory, or two targets with the same output.
func overlaps(cfgs []*Config) []contract.Problem {
	var out []contract.Problem
	for i, a := range cfgs {
		for _, b := range cfgs[i+1:] {
			// Inside another's output: a file in its directory, or
			// anything under its file's path (gen/openapi.yaml/s), which
			// no run could write.
			inside := func(x, y *Config) bool {
				return strings.HasPrefix(strings.ToLower(x.Output), strings.ToLower(y.Output)+"/")
			}
			if strings.EqualFold(a.Output, b.Output) || inside(a, b) || inside(b, a) {
				out = append(out, contract.Problem{Code: CodeBadConfig, Severity: contract.SeverityError,
					Message: fmt.Sprintf("the %s output %s and the %s output %s overlap; give each its own place",
						a.Target.Name, Quoted(a.Output), b.Target.Name, Quoted(b.Output)),
					Hint: "domainforge gen targets"})
			}
		}
	}
	return out
}

func checkText(v string) error {
	switch {
	case strings.TrimSpace(v) == "":
		return fmt.Errorf("it is empty")
	case len(v) > MaxText:
		return fmt.Errorf("it is longer than %d characters", MaxText)
	case strings.ContainsFunc(v, model.HiddenRune):
		return errHidden
	}
	return nil
}

// errHidden is checkText's refusal of a hidden character (model.HiddenRune),
// in one phrase that covers format characters too. Resolve meets it only
// for a value written in
// domainforge.yaml (gen set refuses it first), so its hint is gen set.
var errHidden = errors.New("it has invisible characters (controls or format characters such as zero-width spaces, bidirectional marks or a byte order mark)")

func checkURL(v string) error {
	u, err := url.Parse(v)
	if err != nil || strings.ContainsFunc(v, unicode.IsSpace) || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || strings.HasSuffix(v, "/") {
		return fmt.Errorf("give an http(s) URL with a host, no spaces, no query, no user and no trailing /")
	}
	return nil
}

func checkBaseURI(v string) error {
	if !strings.HasSuffix(v, "/") {
		return fmt.Errorf("give an http(s) URL ending in /")
	}
	return checkURL(strings.TrimSuffix(v, "/"))
}

// host is the namespace as a host name: com.example.checkout is
// checkout.example.com.
func host(p *model.Project) string {
	parts := strings.Split(strings.ToLower(p.Namespace), ".")
	slices.Reverse(parts)
	return strings.Join(parts, ".")
}

func defaultServer(p *model.Project) string  { return "https://" + host(p) }
func defaultBaseURI(p *model.Project) string { return "https://" + host(p) + "/schemas/" }

// KeyView is one key of a target as domainforge.yaml has it: its value
// (the default when the file sets none), where it comes from, how it is
// typed, and what is wrong with it, if anything.
type KeyView struct {
	Setting
	Value    string
	Source   string // FromDefault or FromProject
	Declared bool   // false: a key the file sets that the target does not have
	Problem  string // why it does not resolve; "" when it does
}

// TargetView is a target's keys as the file has them (Inspect).
type TargetView struct {
	Target  *Target
	Enabled bool
	Problem string    // keys the file sets that the target does not have, said once
	Keys    []KeyView // the output, the target's settings, then keys it does not have
}

// Inspect reads every target's keys from p's gen: section without
// resolving it: unlike Resolve it never fails, so a section that does
// not resolve can still be shown and repaired, each key with its own
// problem. problems are Resolve's.
func Inspect(p *model.Project) (views []TargetView, problems []contract.Problem) {
	_, err := Resolve(p, nil)
	problems = contract.ProblemsOf(err)
	byName := map[string]*model.GenTarget{}
	for _, t := range p.Gen {
		byName[t.Name] = t
	}
	var cfgs []*Config
	for _, t := range Targets() {
		pt := byName[t.Name]
		if pt == nil {
			pt = &model.GenTarget{}
		}
		v := TargetView{Target: t, Enabled: t.EnabledByDefault()}
		if pt.Enabled != nil {
			v.Enabled = *pt.Enabled
		}
		for _, s := range t.Keys() {
			kv := KeyView{Setting: s, Value: s.Default(p), Source: FromDefault, Declared: true}
			set, ok := pt.Output, pt.Output != ""
			if !s.path {
				set, ok = pt.Settings[s.Key]
			}
			if ok {
				kv.Value, kv.Source = set, FromProject
			}
			if s.path {
				kv.Problem = t.checkOutput(kv.Value)
			} else {
				kv.Problem = checkSetting(s, kv.Value)
			}
			v.Keys = append(v.Keys, kv)
		}
		relateKeys(t, v.Keys)
		v.Keys, v.Problem = append(v.Keys, unknownKeys(t, pt)...), unknownProblem(t, pt)
		views = append(views, v)
		if v.Enabled || t.EnabledByDefault() {
			cfgs = append(cfgs, &Config{Target: t, Output: v.Keys[0].Value})
		}
	}
	for _, pr := range overlaps(cfgs) {
		for i := range views {
			if k := &views[i].Keys[0]; k.Problem == "" && strings.Contains(pr.Message, "the "+views[i].Target.Name+" output") {
				k.Problem = "overlaps another target's output; give each its own place"
			}
		}
	}
	return views, problems
}

// relateKeys gives the key at fault the problem of t's settings taken
// together (int_min above int_max), when each is valid alone.
func relateKeys(t *Target, keys []KeyView) {
	if t.relate == nil || slices.ContainsFunc(keys, func(k KeyView) bool { return k.Problem != "" }) {
		return
	}
	get := func(key string) string {
		for _, k := range keys {
			if k.Key == key {
				return k.Value
			}
		}
		return ""
	}
	if key, msg := t.relate(get); msg != "" {
		for i := range keys {
			if keys[i].Key == key {
				keys[i].Problem = msg
			}
		}
	}
}

func keysWord(n int) string {
	if n == 1 {
		return "key"
	}
	return "keys"
}

// undeclared are the keys pt's settings: sets that t does not have, sorted.
func undeclared(t *Target, pt *model.GenTarget) []string {
	var out []string
	for k := range pt.Settings {
		if _, ok := t.Key(k); !ok || k == OutputKey {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// unknownKeys are the rows of the keys t does not have: the first
// MaxSettingKeys, each with a short problem (unknownProblem names t's own
// settings once).
func unknownKeys(t *Target, pt *model.GenTarget) []KeyView {
	keys := undeclared(t, pt)
	if len(keys) > MaxSettingKeys {
		keys = keys[:MaxSettingKeys]
	}
	var out []KeyView
	for _, k := range keys {
		out = append(out, KeyView{Setting: Setting{Key: k}, Value: pt.Settings[k], Source: FromProject,
			Problem: "is not a setting of " + t.Name + "; x removes it"})
	}
	return out
}

// unknownProblem says once how many keys pt sets that t does not have.
func unknownProblem(t *Target, pt *model.GenTarget) string {
	n := len(undeclared(t, pt))
	if n == 0 {
		return ""
	}
	msg := fmt.Sprintf("domainforge.yaml sets %d %s %s does not have (its settings: %s)", n, keysWord(n), t.Name, settingKeys(t))
	if n > MaxSettingKeys {
		msg += fmt.Sprintf("; the first %d are listed", MaxSettingKeys)
	}
	return msg
}
