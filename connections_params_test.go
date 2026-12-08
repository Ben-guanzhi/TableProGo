package main

import "testing"

// driverSafeParams 把 URI/配置里的引擎参数透传给驱动 DSN，同时挡掉授予文件
// 系统访问权的开关。这里是有意的权限边界（TableProGo 可作多用户服务端运行），
// 所以行为被钉死在测试里，避免日后"顺手"放开。

func TestDriverSafeParams(t *testing.T) {
	t.Run("空配置返回 nil", func(t *testing.T) {
		if got := driverSafeParams(nil); got != nil {
			t.Errorf("nil 输入应返回 nil，得到 %v", got)
		}
		if got := driverSafeParams(map[string]string{}); got != nil {
			t.Errorf("空 map 应返回 nil，得到 %v", got)
		}
	})

	t.Run("普通参数透传", func(t *testing.T) {
		got := driverSafeParams(map[string]string{
			"connect_timeout":  "5",
			"charset":          "utf8mb4",
			"application_name": "tablepro",
		})
		for k, want := range map[string]string{
			"connect_timeout":  "5",
			"charset":          "utf8mb4",
			"application_name": "tablepro",
		} {
			if got[k] != want {
				t.Errorf("%s 应透传为 %q，得到 %q", k, want, got[k])
			}
		}
		if len(got) != 3 {
			t.Errorf("应有 3 项，得到 %d 项：%v", len(got), got)
		}
	})

	t.Run("allowAllFiles 不论大小写均被挡", func(t *testing.T) {
		got := driverSafeParams(map[string]string{
			"allowAllFiles":   "true",
			"ALLOWALLFILES":   "true",
			" AllowAllFiles ": "true",
			"connect_timeout": "5",
		})
		if len(got) != 1 {
			t.Fatalf("应只余 1 项，得到 %d 项：%v", len(got), got)
		}
		if _, ok := got["connect_timeout"]; !ok {
			t.Errorf("connect_timeout 应保留：%v", got)
		}
	})

	t.Run("不改写输入 map", func(t *testing.T) {
		in := map[string]string{"allowAllFiles": "true", "charset": "utf8mb4"}
		_ = driverSafeParams(in)
		if _, ok := in["allowAllFiles"]; !ok {
			t.Error("driverSafeParams 不应原地改写调用方的 map")
		}
	})
}
