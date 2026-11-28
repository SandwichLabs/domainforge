package textsafe

// Plural is one when n is 1, else many: "1 rule", "2 rules".
func Plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
