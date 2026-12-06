package main

// Extension management API (ADR-001 / P2 T2.7): list, enable, disable and
// uninstall the registered extensions. It talks to the extension runtime only
// through host-sdk/extension; no extension package is imported here.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// ExtensionInfo is what the management screen shows for one extension.
type ExtensionInfo struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	State       string   `json:"state"`
	Runtime     string   `json:"runtime"`
	Entrypoints []string `json:"entrypoints"`
	Permissions []string `json:"permissions"`
	// Unsatisfied lists soft dependencies that are declared but not installed.
	Unsatisfied []string `json:"unsatisfied"`
	// References is the number of in-flight calls holding the extension.
	References int `json:"references"`
	// Disabled says the extension came up switched off by the user.
	Disablable bool `json:"disablable"`
}

// manifestView reads the display fields out of a stored manifest.
type manifestView struct {
	Metadata struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"metadata"`
	Spec struct {
		Entrypoints []struct {
			ID string `json:"id"`
		} `json:"entrypoints"`
	} `json:"spec"`
}

// ListExtensions returns every registered extension.
func (a *App) ListExtensions() []ExtensionInfo {
	if a.ext == nil {
		return []ExtensionInfo{}
	}
	out := make([]ExtensionInfo, 0, len(a.ext.manager.List()))
	for _, s := range a.ext.manager.List() {
		info := ExtensionInfo{
			ID: s.ID, Version: s.Version, State: s.State.String(), Runtime: s.Runtime,
			Permissions: s.Permissions, Unsatisfied: s.Unsatisfied, References: s.References,
			Disablable: true,
		}
		if len(s.Manifest) > 0 {
			var view manifestView
			if err := json.Unmarshal(s.Manifest, &view); err == nil {
				info.Name = view.Metadata.Name
				if info.Version == "" {
					info.Version = view.Metadata.Version
				}
				for _, e := range view.Spec.Entrypoints {
					info.Entrypoints = append(info.Entrypoints, e.ID)
				}
			}
		}
		if info.Name == "" {
			info.Name = info.ID
		}
		out = append(out, info)
	}
	return out
}

// EnableExtension attaches an extension's entrypoints.
func (a *App) EnableExtension(id string) error {
	if a.ext == nil {
		return fmt.Errorf("%w：%s", errExtensionDisabled, id)
	}
	return a.ext.manager.Enable(a.opContext(), id)
}

// DisableExtension detaches an extension's entrypoints without uninstalling it.
func (a *App) DisableExtension(id string) error {
	if a.ext == nil {
		return fmt.Errorf("%w：%s", errExtensionDisabled, id)
	}
	return a.ext.manager.Disable(a.opContext(), id)
}

// UninstallExtension removes an extension and returns the data-export
// reference when there was user data to export.
func (a *App) UninstallExtension(id string) (map[string]any, error) {
	if a.ext == nil {
		return nil, fmt.Errorf("%w：%s", errExtensionDisabled, id)
	}
	ref, err := a.ext.manager.Uninstall(a.opContext(), id, true)
	if err != nil {
		return nil, err
	}
	resp := map[string]any{"id": id, "uninstalled": true}
	if ref != "" {
		resp["exportedRef"] = ref
	}
	return resp, nil
}

// opContext is the request context for one management operation.
func (a *App) opContext() context.Context {
	if a.ctx == nil {
		return context.Background()
	}
	return a.ctx
}

// registerExtensionRoutes wires the management API.
func (a *App) registerExtensionRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/extensions", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(405)
			return
		}
		writeJSON(w, a.ListExtensions())
	})
	type idRequest struct {
		ID string `json:"id"`
	}
	post(a, mux, "/api/extensions/enable", 409, func(a *App, body idRequest) (any, error) {
		if err := a.EnableExtension(body.ID); err != nil {
			return nil, err
		}
		return map[string]string{"id": body.ID, "state": "enabled"}, nil
	})
	post(a, mux, "/api/extensions/disable", 409, func(a *App, body idRequest) (any, error) {
		if err := a.DisableExtension(body.ID); err != nil {
			return nil, err
		}
		return map[string]string{"id": body.ID, "state": "disabled"}, nil
	})
	post(a, mux, "/api/extensions/uninstall", 409, func(a *App, body idRequest) (any, error) {
		return a.UninstallExtension(body.ID)
	})
	// Write audit: read and clear. The extension itself is managed above.
	post(a, mux, "/api/write-audit/list", 409, func(a *App, body struct {
		Limit int `json:"limit"`
	}) (any, error) {
		return a.ListWriteAudit(body.Limit)
	})
	// Server metrics board: one open connection, read-only figures.
	post(a, mux, "/api/server-metrics", 409, func(a *App, body struct {
		ConnID string `json:"connId"`
	}) (any, error) {
		return a.ServerMetrics(body.ConnID)
	})
	post(a, mux, "/api/write-audit/clear", 409, func(a *App, _ struct{}) (any, error) {
		if err := a.ClearWriteAudit(); err != nil {
			return nil, err
		}
		return map[string]bool{"cleared": true}, nil
	})
}
