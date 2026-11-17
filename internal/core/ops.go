package core

// Operations is the operation table: every operation DomainForge exposes, in
// the order commands and tools are generated. Adding an operation means adding
// it here and running `task gen`.
func Operations() []Describer {
	return []Describer{
		Version(),
		SchemaSearch(),
		SchemaShow(),
		SchemaTree(),
		DBStatus(),
		DBPull(),
		ModelStatus(),
		ModelPull(),
		Init(),
		Validate(),
		Export(),
		Apply(),
		Fmt(),
	}
}
