package modeltest

import "strings"

// HostileNames is a corpus of names, values and paths for the tests that
// compare a check before and after a refactor (each package keeps a frozen
// copy of its old check and runs both over this): control, line-break,
// format and invalid bytes, every path trick (absolute, backslash, drive
// letters, empty, . and .. segments, trailing slashes), edge spaces and
// dots, Windows device names, the model files' own names, over-long paths
// and segments, and inputs breaking several rules at once (which rule's
// message wins must not move).
func HostileNames() []string {
	out := []string{
		"", "a", "a.yaml", "gen/openapi.yaml", "gen/schemas", "gen/schemas/order.json", "contexts/ordering/objects/order.yaml",
		"/", "/a", "//a", "a\\b", "\\a", "gen\\openapi.yaml", "C:/x", "C:", "c:x", "contexts/c:x", "gen/c:x.yaml", "gen/C:/x.yaml",
		"1:x.yaml", ":x", "a:b", "a/b:c",
		"a//b", "a/./b", "a/../b", "../a", "./a", "a/", "a//", ".", "..", "a/.", "a/..", "../", "gen/",
		" a", "a ", "gen/ api.yaml", "gen /api.yaml", " gen/api.yaml", "x.", "x ", "gen/x.", "gen/x.yaml.",
		"gen/.hidden.yaml", ".gen/x.yaml", "gen/api.txt", "gen/api", "gen/API.YAML", "gen/api.YML", "gen/api.Json",
		"con.yaml", "gen/CON", "gen/con.yaml", "gen/Lpt1.json", "gen/com9", "gen/nul .yaml", "gen/aux",
		"domainforge.yaml", "glossary.yaml", "requirements.yaml", "contexts", "contexts/x.yaml", "Contexts/x.yaml",
		"gen/.manifest", "GEN/.MANIFEST", "glossary.yaml/x.yaml", "Glossary.YAML/x.json", "gen/.manifest/x.json",
		"\x00", "a\x00b", "a\tb", "a\nb", "a\rb", "a\vb", "a\fb", "a\x1bb", "a\x7fb", "a\u0080b", "a\u0085b", "a\u009bb", "a\u009fb",
		"a\u00a0b", "a\u00adb", "a\u2028b", "a\u2029b", "a\u200bb", "a\u200cb", "a\u200db", "a\u200eb", "a\u202eb", "a\u2066b", "a\ufeffb",
		"\ufeffa", "a\ufffdb", "a\U000e0001b", "a\U0001f468\u200d\U0001f469b", "\xff", "a\xc3", "a\xed\xa0\x80b",
		"gen/a\nb.yaml", "gen/\u202eapi.yaml", "gen/api\u200b.yaml", "gen/\u0085.yaml", "gen/ñ.yaml", "gen/日本.yaml",
		"Checkout", "Checkout\u2028", "Check\nout", "Persian \u0645\u200c\u06cc", "name with spaces", "1.0.0", "0.1.0-beta+x",
		"https://example.com", "x\u00ad",
		// several rules at once
		" ../x", "\x01/../x", "a/C:x/../", "C:x/../y", "a/../C:x", "gen/C:x/.hidden.txt", "/a\\b", "\\\x01", "../\u202e",
		"a\u2028/../b", "gen/ x/../y.yaml", ".x/c:y", "gen/x.yaml/", "contexts/../gen/x.yaml",
	}
	long := strings.Repeat("a", 1025)
	seg := strings.Repeat("s", 256)
	deep := strings.Repeat("d/", 40) + "x.yaml"
	out = append(out, long, long[:1024], "gen/"+long[:1020], "gen/"+long[:1019]+".yaml", seg, seg[:255], "gen/"+seg+".yaml",
		"gen/"+seg[:250]+".yaml", deep, strings.Repeat("d/", 33)+"x", strings.Repeat("d/", 32)+"x", "gen/"+strings.Repeat("x/", 400)+"y.json",
		// over MaxPath with every segment short: only the length refuses it
		"contexts/"+strings.Repeat("x/", 510)+"y.yaml")
	return out
}
