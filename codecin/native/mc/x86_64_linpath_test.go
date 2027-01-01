package mc

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"codecin-native/compiler"
	"codecin-native/ir"
)

// TestWrapELFLargeCodeLayout 验证机器码放在静态数据之后按页对齐的位置,
// 不再与 dataAddr 处的寄存器区 (0x402000) 重叠。此前代码紧跟 ELF 头,
// 上限只有 8072 字节。
func TestWrapELFLargeCodeLayout(t *testing.T) {
	p := &ir.Program{DataWrites: []ir.DataWrite{{Addr: 0x1000, Data: []byte("hello\x00")}}}
	code := make([]byte, 20000)
	for i := range code {
		code[i] = byte(i)
	}
	img := WrapELF(p, code)
	if len(img) < 0x11000+len(code) {
		t.Fatalf("镜像过短: %d", len(img))
	}
	dataOff := dataBase - baseAddr
	if got := string(img[dataOff+0x1000 : dataOff+0x1006]); got != "hello\x00" {
		t.Fatalf("静态数据被覆盖: %q", got)
	}
	if img[entryOff] != 0xB8 || img[entryOff+5] != 0xFF || img[entryOff+6] != 0xE0 {
		t.Fatalf("入口跳转桩不完整: % x", img[entryOff:entryOff+7])
	}
	// 寄存器区在 dataAddr (镜像偏移 0x2000) 处, 不应被机器码覆盖。
	regOff := dataAddr - baseAddr
	if !bytes.Equal(img[regOff:regOff+regCount*8], make([]byte, regCount*8)) {
		t.Fatalf("寄存器区初始内容被覆盖")
	}
	off := bytes.Index(img, code)
	if off < dataOff+0x4F0+64 || off%0x1000 != 0 {
		t.Fatalf("机器码位置异常: %#x", off)
	}
}

// TestPathSyscallsLargeProgramUnderWSL 在真实 x86-64 Linux (WSL) 上运行
// 多条 path_join/basename/dirname 调用: 生成的机器码超过旧的 8072 字节上限,
// 同时验证 POSIX 语义与退出码。
func TestPathSyscallsLargeProgramUnderWSL(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅在 Windows + WSL 下运行")
	}
	if !wslAvailable() {
		t.Skip("WSL 不可用")
	}
	src := `function main() -> int {
    println(path_join("a", "b"))
    println(path_join("a/", "b"))
    println(path_join("", "b"))
    println(path_join("a", ""))
    println(path_basename("a/b/c.txt"))
    println(path_basename("a/b/"))
    println(path_basename("///"))
    println(path_basename(""))
    println(path_dirname("a/b/c.txt"))
    println(path_dirname("x.txt"))
    println(path_dirname("/a"))
    println(path_dirname("a/b/"))
    println(path_dirname("/"))
    return 0
}
`
	prog, err := compiler.Compile(src, "linpath.cin", false)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	code, err := Encode(prog)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(code) <= 8072 {
		t.Fatalf("预期机器码超过旧上限 8072, 实际 %d", len(code))
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "prog")
	if err := os.WriteFile(path, WrapELF(prog, code), 0o755); err != nil {
		t.Fatal(err)
	}
	wslPath := "/mnt/" + string(path[0]|0x20) + filepath.ToSlash(path[2:])
	script := `"` + wslPath + `"; echo rc=$?`
	out, err := wslCmd("sh", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("运行失败: %v\n%s", err, out)
	}
	want := "a/b\na/b\nb\na\nc.txt\nb\n/\n.\na/b\n.\n/\na\n/\nrc=0\n"
	if got := string(out); got != want {
		t.Fatalf("输出不匹配\n得到:\n%s\n期望:\n%s", got, want)
	}
}
