package tlacheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// seeds are modules to start fuzzing from: the generated goldens, the
// hand-written specs and the script's self-test.
func seeds(f *testing.F) []string {
	var out []string
	for _, dir := range []string{
		filepath.Join("..", "gen", "testdata", "tla", "checkout"),
		filepath.Join("..", "gen", "testdata", "tla", "differential"),
		filepath.Join("..", "..", "docs", "specs"),
		filepath.Join("..", "..", "scripts", "testdata", "tla"),
	} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			f.Fatal(err)
		}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".tla") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				f.Fatal(err)
			}
			if len(data) > 64<<10 { // the differential module: its head only
				data = data[:64<<10]
			}
			out = append(out, string(data))
		}
	}
	return out
}

// asM renames a seed's module to M, so the reader finds it.
func asM(src string) string {
	i := strings.Index(src, "MODULE ")
	if i < 0 {
		return src
	}
	j := strings.Index(src[i:], "----")
	if j < 0 {
		return src
	}
	return src[:i] + "MODULE M " + src[i+j:]
}

// Lexing, parsing and resolving any text fails with a problem code or
// succeeds, within the caps: never a panic, never unbounded.
func FuzzLoad(f *testing.F) {
	for _, s := range seeds(f) {
		f.Add(asM(s))
	}
	f.Add(mod("E == /\\ a\n     /\\ b"))
	f.Add(mod("E == [f EXCEPT ![1].a = @]"))
	f.Fuzz(func(t *testing.T, src string) {
		lim := Limits{MaxSourceBytes: 1 << 20, MaxTokens: 1 << 16, MaxNesting: 64, MaxModules: 4}
		_, err := Load("M", readerOf(map[string]string{"M": src, "S_Split": src}), lim)
		if err != nil && CodeOf(err) == "" {
			t.Fatalf("an error with no problem code: %v", err)
		}
	})
}

func FuzzConfig(f *testing.F) {
	f.Add("CONSTANTS\n  IntMin <- Default_IntMin\nSPECIFICATION Spec\nINVARIANT TypeOK\nCHECK_DEADLOCK FALSE\n")
	f.Add("CONSTANT S = {a, b, \"c\", -1}\nINIT Init\nNEXT Next\nPROPERTY P\nCONSTRAINT C\n")
	f.Fuzz(func(t *testing.T, src string) {
		_, err := ParseConfig("M.cfg", []byte(src), Limits{MaxConfigBytes: 1 << 16, MaxNesting: 64})
		if err != nil && CodeOf(err) == "" {
			t.Fatalf("an error with no problem code: %v", err)
		}
	})
}

// Checking any module that loads ends in a verdict or a problem code,
// within small caps.
func FuzzCheck(f *testing.F) {
	f.Add(mod("VARIABLE x\nInit == x = 0\nNext == x < 3 /\\ x' = x + 1\nSpec == Init /\\ [][Next]_x /\\ WF_x(Next)\nP == <>(x = 3)\nI == x < 3"), "PROPERTY P\n")
	f.Add(mod("VARIABLES x, y\nInit == x \\in 1..3 /\\ y = <<x>>\nNext == \\E d \\in {1, 2} : x' = x + d /\\ y' = Append(y, d)\nSpec == Init /\\ [][Next]_<<x, y>>\nI == Len(y) < 4"), "INVARIANT I\n")
	f.Add(mod("VARIABLE r\nInit == r \\in [a : {1, 2}, b : BOOLEAN]\nNext == r' = [r EXCEPT !.a = 3 - @]\nSpec == Init /\\ [][Next]_r\nI == ENABLED Next"), "INVARIANT I\n")
	f.Fuzz(func(t *testing.T, src, checks string) {
		lim := Limits{MaxSourceBytes: 1 << 16, MaxNesting: 64, MaxStates: 2000, MaxSetSize: 10000,
			MaxCallDepth: 200, MaxMemory: 8 << 20, MaxTime: 5 * time.Second}
		sp, err := loadSrc(src, lim)
		if err != nil {
			return
		}
		cfg, err := ParseConfig("M.cfg", []byte("SPECIFICATION Spec\nCHECK_DEADLOCK FALSE\n"+checks), lim)
		if err != nil {
			return
		}
		if _, err := Check(sp, cfg, Options{Limits: lim}); err != nil && CodeOf(err) == "" {
			t.Fatalf("an error with no problem code: %v", err)
		}
	})
}
