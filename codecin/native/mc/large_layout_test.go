package mc

import (
	"encoding/binary"
	"strings"
	"testing"

	"codecin-native/compiler"
)

// TestLargeAArch64LayoutsNoCap 覆盖曾经的 65416/32768 字节代码上限:
// 旧布局把代码塞进 ELF 头到 dataBase 之间 (或固定 64 KiB 的 __TEXT),
// basic.cin 这种 12 万字节的程序直接编译失败。现在数据放在代码之后,
// 两个容器都应能装下大程序, 并且 ELF 带节表 (file 可识别)。
func TestLargeAArch64LayoutsNoCap(t *testing.T) {
	var b strings.Builder
	b.WriteString("function main() -> int {\n    int x = 0\n")
	for i := 0; i < 3000; i++ {
		b.WriteString("    x = x + 1\n")
	}
	b.WriteString("    return 0\n}\n")
	prog, err := compiler.Compile(b.String(), "large.cin", false)
	if err != nil {
		t.Fatalf("编译: %v", err)
	}
	code, err := EncodeAArch64(prog)
	if err != nil {
		t.Fatalf("EncodeAArch64: %v", err)
	}
	if len(code) <= 65416 {
		t.Fatalf("测试程序代码只有 %d 字节, 需要超过旧上限 65416", len(code))
	}

	elf, err := WrapAArch64ELF(prog, code)
	if err != nil {
		t.Fatalf("WrapAArch64ELF: %v", err)
	}
	if err := CheckAArch64ELF(elf); err != nil {
		t.Fatalf("CheckAArch64ELF: %v", err)
	}
	le := binary.LittleEndian
	if le.Uint64(elf[40:]) == 0 || le.Uint16(elf[58:]) != 64 || le.Uint16(elf[60:]) < 3 {
		t.Fatalf("ELF 缺少节表: e_shoff=%d e_shentsize=%d e_shnum=%d",
			le.Uint64(elf[40:]), le.Uint16(elf[58:]), le.Uint16(elf[60:]))
	}
	if filesz := le.Uint64(elf[64+32:]); filesz != uint64(len(elf)-int(le.Uint64(elf[40:]))-int(le.Uint16(elf[60:]))*64-64) && filesz > uint64(len(elf)) {
		t.Fatalf("PT_LOAD 文件大小异常: %d (文件 %d)", filesz, len(elf))
	}

	macho, err := WrapMachO(prog)
	if err != nil {
		t.Fatalf("WrapMachO: %v", err)
	}
	if err := CheckMachO(macho); err != nil {
		t.Fatalf("CheckMachO: %v", err)
	}
	if len(macho) <= 32768 {
		t.Fatalf("Mach-O 只有 %d 字节", len(macho))
	}
}
