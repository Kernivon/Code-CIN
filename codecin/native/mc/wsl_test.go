package mc

import (
	"os/exec"
	"strings"
	"sync"
	"unicode/utf16"
)

// wsl_test.go 里的小工具: 在 Windows 上挑一个**真正能执行命令**的 WSL 发行版。
//
// 本机注册了两个发行版: 默认的 Ubuntu 是 WSL1, fstab 挂载坏掉, 任何命令都
// 返回非零; Ubuntu-26.04 是健康的 WSL2。裸调 `wsl -e ...` 永远落到默认发行版,
// 会把所有 WSL 用例误 skip。探测顺序与 Python 侧 codecin/wsl.py 一致:
// 先试默认发行版, 失败则依次试 `wsl -l -q` 列出的发行版。

var (
	wslOnce sync.Once
	wslBase []string // 例如 {"wsl.exe", "-d", "Ubuntu-26.04", "-e"}; nil 表示不可用
)

func wslPrefix() []string {
	wslOnce.Do(func() {
		path, err := exec.LookPath("wsl")
		if err != nil {
			return
		}
		if wslDistroWorks([]string{path}) {
			wslBase = []string{path, "-e"}
			return
		}
		out, err := exec.Command(path, "-l", "-q").Output()
		if err != nil {
			return
		}
		for _, name := range decodeWSLNames(out) {
			if wslDistroWorks([]string{path, "-d", name}) {
				wslBase = []string{path, "-d", name, "-e"}
				return
			}
		}
	})
	return wslBase
}

// wslDistroWorks 检查 prefix(可执行文件 + 可选的 -d 发行版) 能否跑通命令。
func wslDistroWorks(prefix []string) bool {
	argv := append(append([]string{}, prefix...), "-e", "sh", "-c", "uname -s")
	out, err := exec.Command(argv[0], argv[1:]...).Output()
	return err == nil && strings.Contains(string(out), "Linux")
}

// decodeWSLNames 解码 `wsl -l -q` 的输出: 常规是 UTF-16LE (带 BOM),
// 也兼容纯 UTF-8 的情形。
func decodeWSLNames(raw []byte) []string {
	var text string
	if strings.ContainsRune(string(raw), 0) {
		units := make([]uint16, 0, len(raw)/2)
		for i := 0; i+1 < len(raw); i += 2 {
			units = append(units, uint16(raw[i])|uint16(raw[i+1])<<8)
		}
		text = string(utf16.Decode(units))
	} else {
		text = string(raw)
	}
	seen := map[string]bool{}
	var names []string
	for _, line := range strings.Split(text, "\n") {
		name := strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		if name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

func wslAvailable() bool { return len(wslPrefix()) > 0 }

// wslCmd 构造在可用发行版里执行的命令 (Windows 上才调用)。
func wslCmd(args ...string) *exec.Cmd {
	base := wslPrefix()
	if len(base) == 0 {
		return exec.Command("wsl", args...)
	}
	full := append(append([]string{}, base[1:]...), args...)
	return exec.Command(base[0], full...)
}
