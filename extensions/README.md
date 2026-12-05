# TableProGo built-in extensions

The extensions that ship inside the TableProGo binary (ADR-001 / R7:
`kind=extension`, `runtime=inproc`): enabled by default, can be disabled, can be
uninstalled. Separate Go module so each one depends on the host only through
`hostapi` and never the other way round.

| Package | Entrypoint id | Extension point | Replaces |
|---|---|---|---|
| `sqlformat` | `sql-format` | sql-action | `internal/sqlformat` + the `/api/format-sql` closure |
| `ddltemplate` | `ddl-template` | catalog-object-provider | `GetCreateTableTemplate` |
| `triggers` | `trigger-reader` | catalog-object-provider | the trigger list on the structure page, `GetTriggerDefinition` |
| `export` | `exporter` | exporter | INSERT script, XLSX workbook, Markdown data dictionary |
| `explain` | `explain` | sql-action | `ExplainQuery` / `ExplainPlanTree` (the parser is `explainplan`) |
| `schemacompare` | `schema-compare` | catalog-object-provider | `CompareSchemas` / `ApplySync` |

`builtin` is the table the host registers at startup; each entry's manifest is
in `builtin/manifests/` and must pass the workspace-spec contract:

```bash
# from workspace-spec
node scripts/roundtrip-manifest.mjs --extra-dir ../TableProGo/extensions/builtin/manifests
```

## How the host reaches an extension

1. The host's composition root (`extensions_register.go` in package `main`)
   calls `builtin.NewRegistry` once and keeps the returned manager and
   entrypoint registry.
2. A route calls `App.feature("<entrypoint id>")`. That looks the entrypoint up,
   takes a reference on its component for the call, and returns
   `errExtensionDisabled` when the extension is off or absent.
3. The host asserts the entrypoint to a port interface it defines itself
   (`sqlFormatPort`, `exportPort`, `comparePort`, …). Where the extension's
   types differ from the host's, an adapter in the composition root converts.
4. `extensions_test.go` in the host fails the build if any other file imports
   this module.

## What an extension may ask of the host

`hostapi.Host` is the whole surface: connections, a driver to read with, a
session for statement recipes, run registration (so a statement can be
cancelled), columns, the MySQL-family check, the Safe Mode guard, the export row
cap, history recording, memory accounting and logging. Adding a method is a
reviewed change to that one file.

Tests in this module implement `hostapi.Host` with a fake over in-memory
SQLite; none of them constructs the real application.

## Switching extensions off

`TABLEPRO_DISABLED_EXTENSIONS` takes a comma-separated list of manifest ids, or
`all`; it overrides the saved choices for one run. At runtime use
`GET /api/extensions`, `POST /api/extensions/enable|disable|uninstall`.

## Build note

This module requires `host-sdk v1.1.0` (the extension runtime) and is itself
required by `tablepro-go` at `v0.1.0`. Neither version is tagged yet, so a build
outside the workspace needs the two stand-in `replace` lines in `go.work` until
the tags exist.

## Management screen

`frontend/src/components/BuiltinExtensionsSection.tsx` sits at the top of the
existing extensions page (`ExtensionsPanel.tsx`): state, provided features,
permissions and soft dependencies per extension, and only the operations the
current state allows (`frontend/src/lib/builtinExtensions.ts`).
`TestExtensionManagementEndToEnd` drives the same HTTP calls and checks that the
list, the state machine and the feature route agree.

## Not done

- Installing an extension from a package (P5); the built-ins are registered
  from code.
- A spec-typed manifest loader (waits for the `workspace-spec` release).
