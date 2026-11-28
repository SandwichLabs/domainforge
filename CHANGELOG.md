# Changelog

Every change a user, a script or an agent can see: commands, flags, problem codes, the envelope, the project
format and generated output. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
DomainForge has had no release yet, so everything is under Unreleased. Before a release, names change
outright, with no aliases ([contract.md, Renamed codes](docs/contract.md#renamed-codes)).

## [Unreleased]

### Changed

Problem codes renamed outright, so an agent that branches on an old name must change:

| Old | New | Why |
|---|---|---|
| `import.not_zip`, `import.too_large`, `import.bad_name`, `import.bad_entry`, `import.duplicate`, `import.not_project`, `import.write_failed` (zip import) | `bundle.not_zip`, `bundle.too_large`, `bundle.bad_name`, `bundle.bad_entry`, `bundle.duplicate`, `bundle.not_project`, `bundle.write_failed` | `import.*` is federation's; `import.too_large` and `import.duplicate` meant both |
| `export.bad_name` (zip export) | `bundle.unexportable` | the zip's other side, beside `bundle.bad_name` |
| `tla.no_module` (`gen check --module` names none) | `tla.unknown_module` | `no_module` and `module_not_found` read alike |
| `tla.module_not_found` (an EXTENDS the checker cannot resolve) | `tla.extends_not_found` | the same |
| `project.locked` (a playground tab without the project's lock) | `project.read_only` | beside `projects.locked` (the list of projects' lock, which stays) |
| `tla.canceled` | `tla.cancelled` | one spelling |
| `model.invalid_name`, `model.invalid_type`, `meta.invalid_id` | `model.bad_name`, `model.bad_type`, `meta.bad_id` | `bad_` |
