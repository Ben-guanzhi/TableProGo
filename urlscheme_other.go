//go:build !windows

package main

// The protocol registration is per-platform: Windows uses the per-user
// registry, macOS needs the scheme in Info.plist (the bundle is built by the
// release pipeline), Linux a .desktop file. Only the Windows form is done here
// so the command fails loudly instead of pretending to have registered.
import "fmt"

func registerURLScheme() error {
	return fmt.Errorf("此平台不支持在应用内注册 tabula:// 协议：请在打包时声明（macOS Info.plist / Linux .desktop）")
}

func unregisterURLScheme() error {
	return fmt.Errorf("此平台没有应用内注册的 tabula:// 协议可删除")
}
