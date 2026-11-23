//go:build race

package gen

// fzRandomCases is how many random cases TestTLA_RulesDomainsSound runs:
// fewer under the race detector (a count, never a clock).
const fzRandomCases = 10
