//go:build windows

package main

// Registering the tabula:// protocol on Windows is a per-user registry change
// (HKCU), so it needs no elevation and can be done by the app itself. The
// installer only has to run `tablepro-go --register-url-scheme` once; the
// command line and a running window both work without it, because the OS can
// also be told to hand the link to the executable directly.

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// regKey is the per-user URL protocol registration.
const regKey = `HKCU\Software\Classes\tabula`

// registerURLScheme points the tabula:// protocol at this executable. It is
// idempotent: the same command run twice leaves the same registration.
func registerURLScheme() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	// The arguments go straight to CreateProcess, so the path only needs the
	// quoting that a command line requires — no backslash escaping.
	command := `"` + exe + `" "%1"`
	for _, args := range [][]string{
		{"reg", "add", regKey, "/ve", "/d", "URL:TablePro Go", "/f"},
		{"reg", "add", regKey, "/v", "URL Protocol", "/d", "", "/f"},
		{"reg", "add", regKey + `\shell\open\command`, "/ve", "/d", command, "/f"},
	} {
		if out, err := exec.Command("reg", args[1:]...).CombinedOutput(); err != nil {
			return fmt.Errorf("reg %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// unregisterURLScheme removes the registration.
func unregisterURLScheme() error {
	out, err := exec.Command("reg", "delete", regKey, "/f").CombinedOutput()
	if err != nil {
		return fmt.Errorf("reg delete %s: %v: %s", regKey, err, strings.TrimSpace(string(out)))
	}
	return nil
}
