package main

// TestMain 把 SSH 的 TOFU 主机密钥存档隔进临时目录。
//
// 默认路径是用户真实的 %APPDATA%/tablepro-go/ssh-known-hosts.json
// （sshx.DefaultHostKeyPath），而测试用的是进程内临时 SSH 服务器：它的一次性
// 主机密钥被写进真实存档后，下一次运行一旦复用同一个端口，就会报「主机密钥已
// 变更」而失败——测试之间通过用户的真实文件互相破坏。
//
// 用 SetHostKeyStore 而不是环境变量：defaultHostKeys 是包级变量，在 init 时
// 就读了路径，测试里的 t.Setenv 已经太晚。

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"tablepro-go/sshx"
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "tablepro-ssh-known-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "testmain: temp known_hosts:", err)
		os.Exit(1)
	}
	defer os.RemoveAll(dir)
	sshx.SetHostKeyStore(sshx.NewHostKeyStore(filepath.Join(dir, "known_hosts.json")))
	os.Exit(m.Run())
}
