package mc

// AArch64 后端的宿主信息与命令行功能号 (SYS 93-96, 129-131)。
//
// x86-64 后端在 8.2.0 已有这些功能号 (Windows 在 win64_*.go, Linux 在
// x86_64_linhost.go); 这里补齐 AArch64 的 Linux 与 Darwin 两个目标。
//
// 入口参数约定:
//   * Linux : 入口 sp 指向 argc, sp+8 是 argv;
//   * Darwin: 入口 x0 = argc, x1 = argv (Apple arm64 的 LC_MAIN 入口约定)。
// 序言最开头把它们存进寄存器组区域的保留槽 (scrArg*), 处理器号从这里读。
//
// 运行期状态 (行缓冲/位图/sysinfo 结构) 全部放在寄存器组区域的保留尾部
// (a64Regs + 0x800 起), 不占 VM 堆, 也不会被静态数据覆盖。
//
// 注意: 这里的临时值一律存活在寄存器组槽位里, 不使用 VM 寄存器 R7+ 当下标 ——
// 虽然当前编译器只分配 R0-R6, 但那不是后端之间约定好的保留区。

const (
	// 寄存器组区域的保留槽 (相对 a64Regs 的字节偏移)
	// 注意: 0x480 起是 scrTmp (Darwin stat64 占 144 字节, 到 0x510 为止),
	// 所以从 0x580 开始放本文件的槽位, 不和任何既有临时结构重叠。
	scrArgSp   = 0x580 // Linux: 入口 sp
	scrArgc    = 0x588 // Darwin: 入口 x0 (argc)
	scrArgv    = 0x590 // Darwin: 入口 x1 (argv)
	scrLineLen = 0x598
	scrLinePos = 0x5A0
	scrOutVM   = 0x5A8 // mem_info 输出缓冲的 VM 地址
	scrOutPtr  = 0x5B0 // mem_info 输出游标 (宿主指针)

	// 保留尾部的缓冲区 (相对 a64Regs)
	a64LineBufOff = 0x800  // readline 行缓冲, 4096 字节
	a64CpuMaskOff = 0x1800 // sched_getaffinity 位图, 128 字节
	a64SysInfoOff = 0x1900 // struct sysinfo, 120 字节
	a64AndroidOff = 0x1980 // "/system/build.prop"
	// Darwin sysctl 的入参/出参槽位
	a64MibOff = 0x1A00 // int mib[2]
	a64LenOff = 0x1A08 // size_t oldlenp
	a64OutOff = 0x1A10 // 输出值
)

// a64BranchBack: 发一条 b.<cond> 回到 loop (条件由上一条 cmp 决定)。
func (a *a8) a64BranchBack(cond uint32, loop int) {
	pos := a.phBC(cond)
	a.patch(pos, loop, a64FixBCond)
}

// a64CbnzBack: 发一条 cbnz x<rt> 回到 loop。
func (a *a8) a64CbnzBack(rt int, loop int) {
	pos := a.phCbnz(rt)
	a.patch(pos, loop, a64FixCB)
}

// a64AppendLiteral: 把字面量写到 scrOutPtr 指向处并推进游标。
func (a *a8) a64AppendLiteral(s string) {
	a.ldr(9, a64Regs, scrOutPtr)
	a.putBytes(9, s)
	a.addImmBig(9, 9, int64(len(s)))
	a.str(9, a64Regs, scrOutPtr)
}

// a64AppendCStringFromX0: 把 x0 指向的 VM 字符串 (NUL 结尾) 追加到输出缓冲。
func (a *a8) a64AppendCStringFromX0() {
	a.ldr(9, a64Regs, scrOutPtr)
	a.addReg(10, a64VMB, 0)
	loop := len(a.code)
	a.ldrb(11, 10, 0)
	jEnd := a.phCbz(11)
	a.strb(11, 9, 0)
	a.addImm(10, 10, 1)
	a.addImm(9, 9, 1)
	back := len(a.code)
	a.bAt(loop - back)
	a.patch(jEnd, len(a.code), a64FixCB)
	a.str(9, a64Regs, scrOutPtr)
}

// a64ArgCount: SYS 129 -> argc - 1 (去掉程序名)。
func (a *a8) a64ArgCount() {
	if a.isDarwin() {
		a.ldr(9, a64Regs, scrArgc) // x0 = argc
	} else {
		a.ldr(9, a64Regs, scrArgSp)
		a.ldr(9, 9, 0) // [sp] = argc
	}
	a.movz(10, 0, 0)
	a.cmpImm(9, 0)
	jZero := a.phBC(condEQ)
	a.subImm(10, 9, 1)
	a.patch(jZero, len(a.code), a64FixBCond)
	a.storeRegFrom(10, 0)
}

// a64ArgAt: SYS 130 -> 第 R0 个参数 (不含程序名), 负数/越界返回空串。
func (a *a8) a64ArgAt() {
	a.loadRegTo(9, 0) // x9 = i
	a.movz(10, 0, 0)
	a.cmpReg(9, 10)
	jNeg := a.phBC(condLT) // i < 0 -> 空串

	if a.isDarwin() {
		a.ldr(11, a64Regs, scrArgc) // argc
		a.ldr(12, a64Regs, scrArgv) // argv (&argv[0])
		a.addImm(12, 12, 8)         // &argv[1]: CIN 的 arg(0) 是第一个真实参数
	} else {
		a.ldr(11, a64Regs, scrArgSp)
		a.addImm(12, 11, 16) // &argv[1] = sp + 8 + 8
		a.ldr(11, 11, 0)     // argc = [sp]
	}
	a.subImm(11, 11, 1) // count = argc - 1
	a.cmpReg(9, 11)
	jHigh := a.phBC(condGE) // i >= count -> 空串

	// 第 i 个真实参数 = argv[i+1] (初始栈上的 C 字符串, 宿主指针)
	a.movImm(13, 8)
	a.mulReg(14, 9, 13)
	a.addReg(14, 12, 14)
	a.ldr(14, 14, 0) // x14 = char*

	// strlen
	a.movz(15, 0, 0)
	lenLoop := len(a.code)
	a.ldrbRO(13, 14, 15)
	jLenEnd := a.phCbz(13)
	a.addImm(15, 15, 1)
	back := len(a.code)
	a.bAt(lenLoop - back)
	a.patch(jLenEnd, len(a.code), a64FixCB)

	a.storeRegFrom(15, 7) // R7 = 长度
	a.storeRegFrom(14, 8) // R8 = 源指针 (宿主)
	a.addImm(0, 15, 1)
	a.storeReg(0)
	a.emitMalloc() // R0 = 目标 VM 地址
	a.loadRegTo(12, 0)
	a.addReg(13, a64VMB, 12) // dst 宿主指针
	a.ldr(11, a64Regs, 8*8)  // src
	a.ldr(14, a64Regs, 7*8)  // len
	cpLoop := len(a.code)
	a.cmpImm(14, 0)
	jCpEnd := a.phBC(condEQ)
	a.ldrb(15, 11, 0)
	a.strb(15, 13, 0)
	a.addImm(11, 11, 1)
	a.addImm(13, 13, 1)
	a.subImm(14, 14, 1)
	back2 := len(a.code)
	a.bAt(cpLoop - back2)
	a.patch(jCpEnd, len(a.code), a64FixBCond)
	a.movz(15, 0, 0)
	a.strb(15, 13, 0)
	jDone := a.phB()

	// 空串分支
	a.patch(jNeg, len(a.code), a64FixBCond)
	a.patch(jHigh, len(a.code), a64FixBCond)
	a.movImm(0, 1)
	a.storeReg(0)
	a.emitMalloc()
	a.loadRegTo(9, 0)
	a.addReg(9, a64VMB, 9)
	a.movz(10, 0, 0)
	a.strb(10, 9, 0)
	a.patch(jDone, len(a.code), a64FixB)
}

// a64ReadLine: SYS 131 -> 读一行 (去掉行尾 \r\n), EOF 返回空串。
func (a *a8) a64ReadLine() {
	// pos < len ?
	a.ldr(9, a64Regs, scrLineLen)
	a.ldr(10, a64Regs, scrLinePos)
	a.cmpReg(10, 9)
	jHave := a.phBC(condLO)

	// 补读: read(0, buf, 4095)
	a.movz(0, 0, 0)
	a.addImm(1, a64Regs, a64LineBufOff)
	a.movImm(2, 4095)
	a.sys(63, 3) // read
	jErr := a.bIfErr()
	jZero := a.phCbz(0)
	a.str(0, a64Regs, scrLineLen)
	a.movz(10, 0, 0)
	a.str(10, a64Regs, scrLinePos)

	a.patch(jHave, len(a.code), a64FixBCond)

	// 在缓冲里找 '\n'
	a.ldr(9, a64Regs, scrLineLen)        // len
	a.ldr(10, a64Regs, scrLinePos)       // 起点 pos
	a.addImm(11, a64Regs, a64LineBufOff) // 缓冲基址
	a.movReg(12, 10)                     // 扫描下标
	scan := len(a.code)
	a.cmpReg(12, 9)
	jNoNl := a.phBC(condHS)
	a.ldrbRO(13, 11, 12)
	a.cmpImm(13, 10) // '\n'
	jFound := a.phBC(condEQ)
	a.addImm(12, 12, 1)
	back := len(a.code)
	a.bAt(scan - back)

	a.patch(jFound, len(a.code), a64FixBCond)
	a.addImm(14, 12, 1) // 下一行起点
	a.movReg(15, 12)    // 行尾下标
	jGot := a.phB()
	a.patch(jNoNl, len(a.code), a64FixBCond)
	a.movReg(14, 9)
	a.movReg(15, 9)
	a.patch(jGot, len(a.code), a64FixB)

	a.str(14, a64Regs, scrLinePos)

	a.subReg(21, 15, 10) // x21 = 长度
	a.movz(22, 0, 0)
	a.cmpReg(21, 22)
	jSkip1 := a.phBC(condLE)
	a.subImm(12, 15, 1)
	a.addReg(12, 11, 12)
	a.ldrb(13, 12, 0)
	a.cmpImm(13, 13) // '\r'
	jSkip2 := a.phBC(condNE)
	a.subImm(21, 21, 1)
	a.patch(jSkip1, len(a.code), a64FixBCond)
	a.patch(jSkip2, len(a.code), a64FixBCond)

	// malloc(len+1) 并复制
	a.addImm(0, 21, 1)
	a.storeReg(0)
	a.emitMalloc()
	a.loadRegTo(12, 0)
	a.addReg(13, a64VMB, 12) // dst 宿主指针
	// 注意: x10 仍保存着本行的起始下标; scrLinePos 此时已经是「下一行起点」,
	// 不能从那里再读 (否则每行都会错位成下一行)。
	a.addImm(11, a64Regs, a64LineBufOff)
	a.addReg(11, 11, 10) // src 宿主指针
	a.movReg(14, 21)
	cpLoop := len(a.code)
	a.cmpImm(14, 0)
	jCpEnd := a.phBC(condEQ)
	a.ldrb(15, 11, 0)
	a.strb(15, 13, 0)
	a.addImm(11, 11, 1)
	a.addImm(13, 13, 1)
	a.subImm(14, 14, 1)
	back2 := len(a.code)
	a.bAt(cpLoop - back2)
	a.patch(jCpEnd, len(a.code), a64FixBCond)
	a.movz(15, 0, 0)
	a.strb(15, 13, 0)
	jDone := a.phB()

	// EOF / 空串
	a.patch(jErr, len(a.code), a64FixBCond)
	a.patch(jZero, len(a.code), a64FixCB)
	a.movImm(0, 1)
	a.storeReg(0)
	a.emitMalloc()
	a.loadRegTo(9, 0)
	a.addReg(9, a64VMB, 9)
	a.movz(10, 0, 0)
	a.strb(10, 9, 0)
	a.patch(jDone, len(a.code), a64FixB)
}

// a64CpuCount: SYS 93 -> 逻辑处理器数。
//
// Linux 用 sched_getaffinity 位图计数; Darwin 用 sysctl hw.ncpu。
func (a *a8) a64CpuCount() error {
	if a.isDarwin() {
		// mib = { CTL_HW (6), HW_NCPU (3) }
		a.movImm(9, 0x0000000300000006)
		a.str(9, a64Regs, a64MibOff)
		a.movz(9, 0, 0)
		a.str(9, a64Regs, a64OutOff)
		a.movImm(9, 4)
		a.str(9, a64Regs, a64LenOff)

		a.addImmBig(0, a64Regs, a64MibOff)
		a.movImm(1, 2)
		a.addImmBig(2, a64Regs, a64OutOff)
		a.addImmBig(3, a64Regs, a64LenOff)
		a.movz(4, 0, 0)
		a.movz(5, 0, 0)
		a.sys(0, 202) // sysctl
		jErr := a.bIfErr()
		a.ldr(0, a64Regs, a64OutOff)
		a.storeReg(0)
		jDone := a.phB()
		a.patch(jErr, len(a.code), a64FixBCond)
		a.movImm(0, 1)
		a.storeReg(0)
		a.patch(jDone, len(a.code), a64FixB)
		return nil
	}

	// Linux: 清零 128 字节位图
	a.addImmBig(9, a64Regs, a64CpuMaskOff)
	a.movImm(10, 16)
	zloop := len(a.code)
	a.str(31, 9, 0)
	a.addImm(9, 9, 8)
	a.subImm(10, 10, 1)
	a.a64CbnzBack(10, zloop)

	a.movz(0, 0, 0) // pid = 0
	a.movImm(1, 128)
	a.addImmBig(2, a64Regs, a64CpuMaskOff)
	a.sys(123, 0) // sched_getaffinity
	jErr := a.bIfErr()

	// 统计置位数
	a.movImm(14, 0)
	a.movImm(9, 128)
	a.addImmBig(2, a64Regs, a64CpuMaskOff)
	byteLoop := len(a.code)
	a.ldrb(10, 2, 0)
	a.movImm(11, 8)
	bitLoop := len(a.code)
	a.movImm(12, 1)
	a.andReg(13, 10, 12)
	a.addReg(14, 14, 13)
	a.movImm(12, 1)
	a.lsrv(10, 10, 12)
	a.subImm(11, 11, 1)
	a.a64CbnzBack(11, bitLoop)
	a.addImm(2, 2, 1)
	a.subImm(9, 9, 1)
	a.a64CbnzBack(9, byteLoop)
	a.storeRegFrom(14, 0)
	jDone := a.phB()
	a.patch(jErr, len(a.code), a64FixBCond)
	a.movImm(0, 1)
	a.storeReg(0)
	a.patch(jDone, len(a.code), a64FixB)
	return nil
}

// a64MemInfo: SYS 95 -> {"total_kb":N,"free_kb":M}。
func (a *a8) a64MemInfo() error {
	if a.isDarwin() {
		// 引擎在 macOS 上读不到 /proc/meminfo, mem_info 返回零值 JSON
		// (engine/mem_other.go); 机器码保持同一输出。
		a.emitCString(`{"total_kb":0,"free_kb":0}`)
		return nil
	}
	// 清零 struct sysinfo (120 字节)
	a.addImmBig(9, a64Regs, a64SysInfoOff)
	a.movImm(10, 15)
	zloop := len(a.code)
	a.str(31, 9, 0)
	a.addImm(9, 9, 8)
	a.subImm(10, 10, 1)
	a.a64CbnzBack(10, zloop)

	a.addImmBig(0, a64Regs, a64SysInfoOff)
	a.sys(179, 0) // sysinfo
	jErr := a.bIfErr()

	// total_kb = totalram * mem_unit / 1024  (totalram @ +32, mem_unit @ +104)
	a.ldr(9, a64Regs, a64SysInfoOff+32)
	a.ldr(10, a64Regs, a64SysInfoOff+104)
	a.mulReg(9, 9, 10)
	a.movImm(12, 10)
	a.lsrv(9, 9, 12)
	a.storeRegFrom(9, 7)

	// 输出缓冲 64 字节
	a.movImm(0, 64)
	a.storeReg(0)
	a.emitMalloc()
	a.loadRegTo(9, 0)
	a.str(9, a64Regs, scrOutVM)
	a.addReg(9, a64VMB, 9)
	a.str(9, a64Regs, scrOutPtr)

	a.a64AppendLiteral(`{"total_kb":`)
	// emitITOA 从 VM 寄存器 R0 读整数, 所以先把值放回 R0 槽
	a.ldr(9, a64Regs, 7*8)
	a.storeRegFrom(9, 0)
	a.emitITOA()
	a.a64AppendCStringFromX0()
	a.a64AppendLiteral(`,"free_kb":`)

	// free_kb = freeram * mem_unit / 1024  (freeram @ +40)
	a.ldr(9, a64Regs, a64SysInfoOff+40)
	a.ldr(10, a64Regs, a64SysInfoOff+104)
	a.mulReg(9, 9, 10)
	a.movImm(12, 10)
	a.lsrv(9, 9, 12)
	a.storeRegFrom(9, 0)
	a.emitITOA()
	a.a64AppendCStringFromX0()
	a.a64AppendLiteral(`}`)

	a.ldr(9, a64Regs, scrOutPtr)
	a.movz(10, 0, 0)
	a.strb(10, 9, 0)

	a.ldr(9, a64Regs, scrOutVM)
	a.storeRegFrom(9, 0)
	jDone := a.phB()

	a.patch(jErr, len(a.code), a64FixBCond)
	a.emitCString(`{"total_kb":0,"free_kb":0}`)
	a.patch(jDone, len(a.code), a64FixB)
	return nil
}

// a64IsAndroid: SYS 96 -> /system/build.prop 存在则 1, 否则 0。
func (a *a8) a64IsAndroid() error {
	const p = "/system/build.prop"
	a.addImmBig(9, a64Regs, a64AndroidOff)
	a.putBytes(9, p)
	a.movz(10, 0, 0)
	a.strb(10, 9, int32(len(p)))

	if a.isDarwin() {
		a.addImmBig(0, a64Regs, a64AndroidOff)
		a.movz(1, 0, 0)
		a.sys(0, 33) // access(path, F_OK)
	} else {
		a.movImm(0, ^uint64(0)-99) // AT_FDCWD = -100
		a.addImmBig(1, a64Regs, a64AndroidOff)
		a.movz(2, 0, 0)
		a.movz(3, 0, 0)
		a.sys(48, 0) // faccessat
	}
	a.cmpImm(0, 0)
	a.cset(11, condEQ)
	a.storeRegFrom(11, 0)
	return nil
}
