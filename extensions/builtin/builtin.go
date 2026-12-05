// Package builtin is the table of extensions that ship inside the TableProGo
// binary (ADR-001 R7: kind=extension, runtime=inproc — enabled by default,
// can be disabled, can be uninstalled).
//
// This is the only package outside the host's composition root that knows the
// extension packages by name. The application registers the table once at
// startup and afterwards reaches each feature through its entrypoint id, so a
// disabled extension is simply absent from the registry.
package builtin

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/Ben-guanzhi/host-sdk/extension"
	"github.com/Ben-guanzhi/workspace-spec/gen/go/spec"

	"github.com/Ben-guanzhi/TableProGo/extensions/ddltemplate"
	"github.com/Ben-guanzhi/TableProGo/extensions/explain"
	"github.com/Ben-guanzhi/TableProGo/extensions/export"
	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
	"github.com/Ben-guanzhi/TableProGo/extensions/schemacompare"
	"github.com/Ben-guanzhi/TableProGo/extensions/sqlformat"
	"github.com/Ben-guanzhi/TableProGo/extensions/triggers"
)

//go:embed manifests/*.json
var manifests embed.FS

// Definition is one built-in extension.
type Definition struct {
	// ID is the manifest id (com.bengz.ext.*).
	ID string
	// Kind is the extension point of its single entrypoint.
	Kind extension.Kind
	// EntrypointID is the id the host looks the feature up by.
	EntrypointID string
	// Build creates the extension object for one host.
	Build func(host hostapi.Host) any
}

// All lists every built-in extension, ordered by id.
var All = []Definition{
	{ID: sqlformat.ID, Kind: extension.KindSQLAction, EntrypointID: sqlformat.EntrypointID, Build: func(h hostapi.Host) any { return sqlformat.New(h) }},
	{ID: ddltemplate.ID, Kind: extension.KindCatalogObjectProvider, EntrypointID: ddltemplate.EntrypointID, Build: func(h hostapi.Host) any { return ddltemplate.New(h) }},
	{ID: triggers.ID, Kind: extension.KindCatalogObjectProvider, EntrypointID: triggers.EntrypointID, Build: func(h hostapi.Host) any { return triggers.New(h) }},
	{ID: export.ID, Kind: extension.KindExporter, EntrypointID: export.EntrypointID, Build: func(h hostapi.Host) any { return export.New(h) }},
	{ID: explain.ID, Kind: extension.KindSQLAction, EntrypointID: explain.EntrypointID, Build: func(h hostapi.Host) any { return explain.New(h) }},
	{ID: schemacompare.ID, Kind: extension.KindCatalogObjectProvider, EntrypointID: schemacompare.EntrypointID, Build: func(h hostapi.Host) any { return schemacompare.New(h) }},
}

func init() { sort.Slice(All, func(i, j int) bool { return All[i].ID < All[j].ID }) }

func byID(id string) (Definition, bool) {
	for _, d := range All {
		if d.ID == id {
			return d, true
		}
	}
	return Definition{}, false
}

// Manifest returns the embedded manifest of one built-in extension.
func Manifest(id string) (json.RawMessage, error) {
	data, err := manifests.ReadFile("manifests/" + map[string]string{
		sqlformat.ID: "sql-format", ddltemplate.ID: "ddl-viewer", triggers.ID: "triggers", export.ID: "export", explain.ID: "explain", schemacompare.ID: "schema-compare",
	}[id] + ".json")
	if err != nil {
		return nil, fmt.Errorf("builtin %s: %w", id, err)
	}
	return json.RawMessage(data), nil
}

// readManifest loads and validates one embedded manifest through the contract
// loader, so a manifest file that drifts from the workspace-spec schema (or
// from the definition table) fails at registration instead of at use.
func readManifest(def Definition) (*spec.ExtensionManifest, error) {
	raw, err := Manifest(def.ID)
	if err != nil {
		return nil, err
	}
	m, err := extension.LoadManifest(raw)
	if err != nil {
		return nil, fmt.Errorf("builtin %s: %w", def.ID, err)
	}
	if m.Metadata.Id != def.ID {
		return nil, fmt.Errorf("builtin %s: manifest id is %s", def.ID, m.Metadata.Id)
	}
	if len(m.Spec.Entrypoints) != 1 || m.Spec.Entrypoints[0].Id != def.EntrypointID || spec.EntrypointType_wire_name[m.Spec.Entrypoints[0].Type] != string(def.Kind) {
		return nil, fmt.Errorf("builtin %s: manifest entrypoints %v do not match definition (%s, %s)", def.ID, m.Spec.Entrypoints, def.EntrypointID, def.Kind)
	}
	return m, nil
}

// Registry owns the extension manager and the entrypoint registry of one host.
type Registry struct {
	manager *extension.Manager
	points  *extension.Points
	host    hostapi.Host
	wrap    func(Definition, any) any
}

// NewRegistry installs every built-in extension into a fresh registry. The
// ones listed in disabled come up Disabled instead of Enabled; nil means all
// enabled. wrap, when not nil, turns an extension object into the port the
// host asserts it to; nil attaches the raw object. The returned registry is
// already bound, so the caller only has to keep it for the lifetime of the
// process.
func NewRegistry(ctx context.Context, store extension.Store, host hostapi.Host, disabled map[string]bool, wrap func(Definition, any) any) (*Registry, error) {
	r := &Registry{points: extension.NewPoints(), host: host, wrap: wrap}
	r.manager = extension.NewManager(store, extension.NewBroker(extension.BrokerOptions{}), extension.Hooks{
		Enable:  r.enable,
		Disable: func(_ context.Context, id string) error { r.points.Detach(id); return nil },
	})
	r.points.Bind(r.manager)
	for _, def := range All {
		manifest, err := Manifest(def.ID)
		if err != nil {
			return nil, err
		}
		m, err := readManifest(def)
		if err != nil {
			return nil, err
		}
		permissions := make([]string, 0, len(m.Spec.Permissions))
		for _, p := range m.Spec.Permissions {
			permissions = append(permissions, spec.Permission_wire_name[p])
		}
		if _, err := r.manager.Install(ctx, extension.InstallOptions{
			ID: def.ID, Version: m.Metadata.Version, Runtime: spec.ExtensionRuntime_wire_name[m.Spec.Runtime],
			Permissions: permissions, Manifest: manifest,
			RequiresNoActiveConnection: m.Spec.Uninstall.RequiresNoActiveConnection,
		}); err != nil {
			return nil, fmt.Errorf("install builtin %s: %w", def.ID, err)
		}
		if disabled[def.ID] {
			// Comes up Disabled without ever attaching its entrypoints.
			if err := r.manager.MarkDisabled(ctx, def.ID); err != nil {
				return nil, fmt.Errorf("disable builtin %s: %w", def.ID, err)
			}
		} else if err := r.manager.Enable(ctx, def.ID); err != nil {
			return nil, fmt.Errorf("enable builtin %s: %w", def.ID, err)
		}
	}
	return r, nil
}

func (r *Registry) enable(_ context.Context, id string) error {
	def, ok := byID(id)
	if !ok {
		return fmt.Errorf("builtin %s: unknown", id)
	}
	impl := def.Build(r.host)
	if r.wrap != nil {
		impl = r.wrap(def, impl)
	}
	return r.points.AttachImpl(id, def.Kind, def.EntrypointID, impl)
}

// Manager exposes the lifecycle manager (enable / disable / uninstall).
func (r *Registry) Manager() *extension.Manager { return r.manager }

// Points exposes the entrypoint registry.
func (r *Registry) Points() *extension.Points { return r.points }
