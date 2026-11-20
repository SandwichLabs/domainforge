package core

// TemplateSource is a template's document as embedded, for tests.
func TemplateSource(name string) ([]byte, error) {
	return templateFS.ReadFile("templates/" + name + ".yaml")
}
