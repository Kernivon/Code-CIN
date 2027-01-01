package mc

import (
	"strings"
	"testing"

	"codecin-native/compiler"
	"codecin-native/ir"
)

// runA64Linux / runA64Darwin: 用解释器执行 AArch64 产物, 可指定 argv 与 stdin。
func runA64Linux(t *testing.T, prog *ir.Program, args []string, stdin string) *a64CPU {
	t.Helper()
	code, err := EncodeAArch64(prog)
	if err != nil {
		t.Fatalf("EncodeAArch64: %v", err)
	}
	img, err := WrapAArch64ELF(prog, code)
	if err != nil {
		t.Fatalf("WrapAArch64ELF: %v", err)
	}
	if err := CheckAArch64ELF(img); err != nil {
		t.Fatalf("CheckAArch64ELF: %v", err)
	}
	cpu := &a64CPU{
		mem:    newEmuMem(),
		files:  map[int]*emuFile{},
		base:   0x100000000,
		sp:     0x200000000,
		numCPU: 4,
		stdin:  []byte(stdin),
	}
	setupEntryArgs(cpu, args)
	cpu.mem.write(baseAddr, img)
	cpu.run(50_000_000)
	if cpu.err != "" {
		t.Fatalf("执行失败: %s", cpu.err)
	}
	return cpu
}

func runA64Darwin(t *testing.T, prog *ir.Program, args []string, stdin string) *a64CPU {
	t.Helper()
	img, err := WrapMachO(prog)
	if err != nil {
		t.Fatalf("WrapMachO: %v", err)
	}
	cpu := &a64CPU{
		mem:        newEmuMem(),
		files:      map[int]*emuFile{},
		base:       0x1000000000,
		sp:         0x200000000000,
		darwinMode: true,
		numCPU:     4,
		stdin:      []byte(stdin),
	}
	setupEntryArgs(cpu, args)
	cpu.mem.write(machTextVAddr, img)
	cpu.runFrom(machTextVAddr+machoEntryOff(t, img), 50_000_000)
	if cpu.err != "" {
		t.Fatalf("执行失败: %s", cpu.err)
	}
	return cpu
}

func compileForTest(t *testing.T, src string) *ir.Program {
	t.Helper()
	prog, err := compiler.Compile(src, "t.cin", false)
	if err != nil {
		t.Fatalf("编译: %v", err)
	}
	return prog
}

const hostInfoSrc = `
function main() -> int {
    println(cpu_count())
    println(arch_name())
    println(mem_info())
    println(is_android())
    return 0
}
`

func TestAArch64HostInfoLinux(t *testing.T) {
	cpu := runA64Linux(t, compileForTest(t, hostInfoSrc), nil, "")
	want := "4\narm64\n{\"total_kb\":8388608,\"free_kb\":4194304}\n0\n"
	if got := cpu.out.String(); got != want {
		t.Fatalf("输出不符:\n got: %q\nwant: %q", got, want)
	}
}

func TestAArch64HostInfoDarwin(t *testing.T) {
	cpu := runA64Darwin(t, compileForTest(t, hostInfoSrc), nil, "")
	// 引擎在 macOS 上读不到 /proc/meminfo, mem_info 返回零值 JSON
	want := "4\narm64\n{\"total_kb\":0,\"free_kb\":0}\n0\n"
	if got := cpu.out.String(); got != want {
		t.Fatalf("输出不符:\n got: %q\nwant: %q", got, want)
	}
}

const argsSrc = `
function main() -> int {
    int n = arg_count()
    println(n)
    int i = 0
    while (i < n) {
        println(arg(i))
        i = i + 1
    }
    println("<" + arg(99) + ">")
    println("<" + arg(-1) + ">")
    return 0
}
`

func TestAArch64ArgsLinux(t *testing.T) {
	cpu := runA64Linux(t, compileForTest(t, argsSrc),
		[]string{"/tmp/prog", "one", "two words", "three"}, "")
	want := "3\none\ntwo words\nthree\n<>\n<>\n"
	if got := cpu.out.String(); got != want {
		t.Fatalf("输出不符:\n got: %q\nwant: %q", got, want)
	}
}

func TestAArch64ArgsDarwin(t *testing.T) {
	cpu := runA64Darwin(t, compileForTest(t, argsSrc),
		[]string{"/bin/prog", "one", "two words", "three"}, "")
	want := "3\none\ntwo words\nthree\n<>\n<>\n"
	if got := cpu.out.String(); got != want {
		t.Fatalf("输出不符:\n got: %q\nwant: %q", got, want)
	}
}

const readlineSrc = `
function main() -> int {
    string a = input_str()
    string b = input_str()
    string c = input_str()
    string d = input_str()
    println("1=[" + a + "]")
    println("2=[" + b + "]")
    println("3=[" + c + "]")
    println("4=[" + d + "]")
    return 0
}
`

func TestAArch64ReadLineLinux(t *testing.T) {
	cpu := runA64Linux(t, compileForTest(t, readlineSrc), nil,
		"alpha\r\nbeta\ngamma\n")
	want := "1=[alpha]\n2=[beta]\n3=[gamma]\n4=[]\n"
	if got := cpu.out.String(); got != want {
		t.Fatalf("输出不符:\n got: %q\nwant: %q", got, want)
	}
}

func TestAArch64ReadLineDarwin(t *testing.T) {
	cpu := runA64Darwin(t, compileForTest(t, readlineSrc), nil,
		"alpha\nbeta\r\ngamma")
	want := "1=[alpha]\n2=[beta]\n3=[gamma]\n4=[]\n"
	got := strings.ReplaceAll(cpu.out.String(), "\r\n", "\n")
	if got != want {
		t.Fatalf("输出不符:\n got: %q\nwant: %q", got, want)
	}
}
