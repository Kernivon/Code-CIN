package mc

// Linux x86-64 后端补充的宿主信息与命令行功能号 (SYS 93-96, 129-131)。
//
// 8.2.0 把这几个功能号实现在了 Windows 上 (win64_hostinfo.go / win64_args.go);
// 这里补齐同一份语义的 x86_64-linux 版本, 让 `cincc -target x86_64-linux`
// 编出的产物也能拿到 argv、读标准输入与查询宿主信息。
//
// 存放约定:
//   * 入口 rsp (指向 argc) 在序言最开头保存到 linEntrySp;
//   * 行缓冲等运行期状态放在映像里 dataAddr 与 dataBase 之间的空闲区
//     (WrapELF 把整段都映射为 RWX, 未写到的字节是 0);
//   * 返回值若是字符串, 一律是 **VM 地址** (相对 r15), 与其它 SYS 一致。

const (
	linEntrySp     = dataBase - 0x100  // 8 字节: 入口 rsp (指向 argc)
	linLineLen     = dataBase - 0xF8   // 8 字节: 行缓冲里已读字节数
	linLinePos     = dataBase - 0xF0   // 8 字节: 下一次读取从哪开始
	linLineBuf     = dataBase - 0x1500 // 4096 字节行缓冲
	linCpuMask     = dataBase - 0x1600 // 128 字节: sched_getaffinity 位图
	linSysinfo     = dataBase - 0x1800 // struct sysinfo (120 字节)
	linAndroidPath = dataBase - 0x1900 // "/system/build.prop"
)

func (e *Encoder) linMovAbsRAX(addr int32) { // mov rax, [abs32]
	e.raw(0x48, 0x8B, 0x04, 0x25)
	e.imm32(addr)
}

func (e *Encoder) linStoreAbsRAX(addr int32) { // mov [abs32], rax
	e.raw(0x48, 0x89, 0x04, 0x25)
	e.imm32(addr)
}

func (e *Encoder) linStoreAbsImm(addr int32, v int32) { // mov qword [abs32], imm32
	e.raw(0x48, 0xC7, 0x04, 0x25)
	e.imm32(addr)
	e.imm32(v)
}

// linEmptyString: R0 = 新分配的一个 VM 空串 (1 字节, 内容为 NUL)。
func (e *Encoder) linEmptyString() {
	e.raw(0x48, 0xC7, 0xC0) // mov rax, 1
	e.imm32(1)
	e.storeReg(0)
	e.emitMalloc()          // R0 = VM 地址
	e.loadReg(0)            // rax = VM 地址
	e.raw(0x4C, 0x89, 0xFF) // mov rdi, r15
	e.raw(0x48, 0x01, 0xC7) // add rdi, rax
	e.raw(0xC6, 0x07, 0x00) // mov byte [rdi], 0
}

// linArgCount: SYS 129 -> argc - 1 (去掉程序名本身)。
func (e *Encoder) linArgCount() {
	e.linMovAbsRAX(linEntrySp) // rax = 入口 rsp
	e.raw(0x48, 0x8B, 0x00)    // rax = [rsp] = argc
	e.raw(0x48, 0x85, 0xC0)    // test rax, rax
	e.raw(0x0F, 0x84)          // jz 零分支
	jZero := e.imm32Pos()
	e.raw(0x48, 0xFF, 0xC8) // dec rax
	e.raw(0xE9)             // jmp 结束
	jDone := e.imm32Pos()
	e.patchRel(jZero, len(e.code))
	e.raw(0x48, 0x31, 0xC0) // xor rax, rax
	e.patchRel(jDone, len(e.code))
	e.storeReg(0)
}

// linArgAt: SYS 130 -> 第 R0 个参数 (不含程序名), 负数/越界返回空串。
func (e *Encoder) linArgAt() {
	e.loadReg(0)
	e.storeReg(7)           // R7 = i
	e.raw(0x48, 0x85, 0xC0) // test rax, rax
	e.raw(0x0F, 0x88)       // js 负索引 -> 空串
	jNeg := e.imm32Pos()

	e.linMovAbsRAX(linEntrySp) // rax = 入口 rsp
	e.raw(0x48, 0x8B, 0x08)    // rcx = [rsp] = argc
	e.raw(0x48, 0xFF, 0xC9)    // dec rcx (可传参数个数)
	e.loadReg(7)               // rax = i
	e.raw(0x48, 0x39, 0xC8)    // cmp rax, rcx
	e.raw(0x0F, 0x83)          // jae 越界 -> 空串
	jHigh := e.imm32Pos()

	// argv[0] 是程序路径; CIN 的 arg(0) 是第一个真实参数 -> 取 argv[i+1]
	e.linMovAbsRAX(linEntrySp)    // rax = rsp
	e.raw(0x48, 0x8D, 0x50, 0x10) // lea rdx, [rax+16] (&argv[1])
	e.loadReg(7)                  // rax = i
	e.raw(0x48, 0x8B, 0x34, 0xC2) // mov rsi, [rdx + rax*8]  (argv[i+1])
	// 计算长度 (rsi 是宿主指针)
	e.raw(0x48, 0x31, 0xC9) // xor rcx, rcx
	lenLoop := len(e.code)
	e.raw(0x80, 0x3C, 0x0E, 0x00) // cmp byte [rsi+rcx], 0
	e.raw(0x0F, 0x84)
	jLenDone := e.imm32Pos()
	e.raw(0x48, 0xFF, 0xC1) // inc rcx
	e.raw(0xE9)
	e.imm32(int32(lenLoop - (len(e.code) + 4)))
	e.patchRel(jLenDone, len(e.code))

	e.raw(0x48, 0x89, 0xF0)       // mov rax, rsi
	e.storeReg(8)                 // R8 = 源指针 (宿主)
	e.raw(0x48, 0x89, 0xC8)       // mov rax, rcx
	e.storeReg(9)                 // R9 = 长度
	e.raw(0x48, 0x8D, 0x41, 0x01) // lea rax, [rcx+1]
	e.storeReg(0)
	e.emitMalloc()          // R0 = 目标 VM 地址
	e.loadReg(0)            // rax = 目标 VM 地址
	e.raw(0x4C, 0x89, 0xFF) // mov rdi, r15
	e.raw(0x48, 0x01, 0xC7) // add rdi, rax
	e.loadReg(8)            // rax = 源
	e.raw(0x48, 0x89, 0xC6) // mov rsi, rax
	e.loadReg(9)            // rax = 长度
	e.raw(0x48, 0x89, 0xC1) // mov rcx, rax
	e.raw(0xF3, 0xA4)       // rep movsb
	e.raw(0xC6, 0x07, 0x00) // mov byte [rdi], 0
	e.raw(0xE9)             // jmp 结束
	jDone := e.imm32Pos()

	e.patchRel(jNeg, len(e.code))
	e.patchRel(jHigh, len(e.code))
	e.linEmptyString()
	e.patchRel(jDone, len(e.code))
}

// linReadLine: SYS 131 -> 从标准输入读一行 (去掉行尾 \r\n)。
//
// 缓冲区在映像空闲区 linLineBuf, 已读长度 / 当前位置保存在 linLineLen /
// linLinePos。一次 read 可能读进多行, 后续调用先在缓冲里找 '\n', 没有才再读。
// EOF 返回空串。
func (e *Encoder) linReadLine() {
	// if pos < len -> 已有数据
	e.linMovAbsRAX(linLineLen)    // rax = len
	e.raw(0x48, 0x8B, 0x14, 0x25) // mov rdx, [linLinePos]
	e.imm32(linLinePos)
	e.raw(0x48, 0x39, 0xC2) // cmp rdx, rax  (pos - len)
	e.raw(0x0F, 0x82)       // jb 已有数据
	jHave := e.imm32Pos()

	// 补读: read(0, linLineBuf, 4095)
	e.raw(0x48, 0xC7, 0xC7) // mov rdi, 0 (fd)
	e.imm32(0)
	e.raw(0x48, 0xC7, 0xC6) // mov rsi, linLineBuf
	e.imm32(linLineBuf)
	e.raw(0x48, 0xC7, 0xC2) // mov rdx, 4095
	e.imm32(4095)
	e.raw(0x48, 0x31, 0xC0) // xor rax, rax (SYS_read = 0)
	e.raw(0x0F, 0x05)       // syscall
	e.raw(0x48, 0x85, 0xC0) // test rax, rax
	e.raw(0x0F, 0x8E)       // jle -> EOF
	jEof := e.imm32Pos()
	e.linStoreAbsRAX(linLineLen)
	e.linStoreAbsImm(linLinePos, 0)

	e.patchRel(jHave, len(e.code))

	// ---- 在缓冲里找 '\n' ----
	e.linMovAbsRAX(linLineLen)
	e.raw(0x49, 0x89, 0xC0) // mov r8, rax  (len)
	e.linMovAbsRAX(linLinePos)
	e.raw(0x48, 0x89, 0xC1) // mov rcx, rax (起始位置)
	e.raw(0x48, 0x89, 0xCA) // mov rdx, rcx (扫描下标)
	e.raw(0xBE)             // mov esi, linLineBuf
	e.imm32(linLineBuf)
	scan := len(e.code)
	// cmp rdx, r8: 0x48 39 C2 是 cmp rdx, rax (rax 此刻是行起点, 不是缓冲末尾),
	// 会让循环第一次比较就退出、永远找不到 '\n'。比较 r8 要 REX.R=1 -> 0x4C。
	e.raw(0x4C, 0x39, 0xC2) // cmp rdx, r8
	e.raw(0x0F, 0x83)       // jae 没找到 -> 取到缓冲区末尾
	jNoNl := e.imm32Pos()
	e.raw(0x80, 0x3C, 0x16, 0x0A) // cmp byte [rsi+rdx], '\n'
	e.raw(0x0F, 0x84)             // je 找到
	jFound := e.imm32Pos()
	e.raw(0x48, 0xFF, 0xC2) // inc rdx
	e.raw(0xE9)
	e.imm32(int32(scan - (len(e.code) + 4)))

	e.patchRel(jFound, len(e.code))
	e.raw(0x4C, 0x8D, 0x4A, 0x01) // lea r9, [rdx+1]  (下一行起点)
	e.raw(0x49, 0x89, 0xD2)       // mov r10, rdx     (行尾下标)
	e.raw(0xE9)
	jGot := e.imm32Pos()

	e.patchRel(jNoNl, len(e.code))
	e.raw(0x4D, 0x89, 0xC1) // mov r9, r8
	e.raw(0x4D, 0x89, 0xC2) // mov r10, r8

	e.patchRel(jGot, len(e.code))
	e.raw(0x4C, 0x89, 0x0C, 0x25) // mov [linLinePos], r9
	e.imm32(linLinePos)

	// 行长度 = r10 - rcx; 行尾 '\r' 去掉一个
	e.raw(0x4C, 0x89, 0xD0) // mov rax, r10
	e.raw(0x48, 0x29, 0xC8) // sub rax, rcx (长度)
	e.raw(0x48, 0x85, 0xC0) // test rax, rax
	e.raw(0x0F, 0x84)       // jz 不修剪
	jNoStrip1 := e.imm32Pos()
	// cmp byte [rsi + r10 - 1], '\r'
	e.raw(0x4D, 0x8D, 0x5A, 0xFF)       // lea r11, [r10-1]
	e.raw(0x42, 0x80, 0x3C, 0x1E, 0x0D) // cmp byte [rsi+r11], '\r'
	e.raw(0x0F, 0x85)                   // jne 不修剪
	jNoStrip2 := e.imm32Pos()
	e.raw(0x48, 0xFF, 0xC8) // dec rax

	e.patchRel(jNoStrip1, len(e.code))
	e.patchRel(jNoStrip2, len(e.code))

	// 复制到 VM 堆
	e.storeReg(9)           // R9 = 长度
	e.raw(0x48, 0x89, 0xC8) // mov rax, rcx (起点)
	e.storeReg(7)           // R7 = 起点
	e.loadReg(9)            // rax = 长度
	e.raw(0x48, 0xFF, 0xC0) // inc rax
	e.storeReg(0)
	e.emitMalloc() // R0 = 目标 VM 地址
	e.loadReg(0)
	e.raw(0x4C, 0x89, 0xFF) // mov rdi, r15
	e.raw(0x48, 0x01, 0xC7) // add rdi, rax
	e.raw(0xBE)             // mov esi, linLineBuf
	e.imm32(linLineBuf)
	e.loadReg(7)            // rax = 起点
	e.raw(0x48, 0x01, 0xC6) // add rsi, rax
	e.loadReg(9)            // rax = 长度
	e.raw(0x48, 0x89, 0xC1) // mov rcx, rax
	e.raw(0xF3, 0xA4)       // rep movsb
	e.raw(0xC6, 0x07, 0x00) // mov byte [rdi], 0
	e.raw(0xE9)             // jmp 结束
	jDone := e.imm32Pos()

	e.patchRel(jEof, len(e.code))
	e.linEmptyString()
	e.patchRel(jDone, len(e.code))
}

// linCpuCount: SYS 93 -> 逻辑处理器数 (sched_getaffinity 位图计数)。
func (e *Encoder) linCpuCount() {
	// 清零位图
	e.raw(0xBF) // mov edi, linCpuMask
	e.imm32(linCpuMask)
	e.raw(0x31, 0xC0) // xor eax, eax
	e.raw(0xB9)       // mov ecx, 128
	e.imm32(128)
	e.raw(0xF3, 0xAA) // rep stosb

	// sched_getaffinity(0, 128, mask)
	e.raw(0x31, 0xFF) // xor edi, edi
	e.raw(0xBE)       // mov esi, 128
	e.imm32(128)
	e.raw(0xBA) // mov edx, linCpuMask
	e.imm32(linCpuMask)
	e.raw(0xB8) // mov eax, 204
	e.imm32(204)
	e.raw(0x0F, 0x05)       // syscall
	e.raw(0x48, 0x85, 0xC0) // test rax, rax
	e.raw(0x0F, 0x88)       // js 失败 -> 1
	jFail := e.imm32Pos()

	e.raw(0x45, 0x31, 0xC0) // xor r8d, r8d (总数)
	e.raw(0xBE)             // mov esi, linCpuMask
	e.imm32(linCpuMask)
	e.raw(0xB9) // mov ecx, 128
	e.imm32(128)
	byteLoop := len(e.code)
	e.raw(0x0F, 0xB6, 0x06) // movzx eax, byte [rsi]
	e.raw(0xBA)             // mov edx, 8
	e.imm32(8)
	bitLoop := len(e.code)
	e.raw(0x41, 0x89, 0xC1)       // mov r9d, eax
	e.raw(0x41, 0x83, 0xE1, 0x01) // and r9d, 1
	e.raw(0x4D, 0x01, 0xC8)       // add r8, r9
	e.raw(0xD1, 0xE8)             // shr eax, 1
	e.raw(0xFF, 0xCA)             // dec edx
	e.raw(0x0F, 0x85)
	e.imm32(int32(bitLoop - (len(e.code) + 4)))
	e.raw(0x48, 0xFF, 0xC6) // inc rsi
	e.raw(0xFF, 0xC9)       // dec ecx
	e.raw(0x0F, 0x85)
	e.imm32(int32(byteLoop - (len(e.code) + 4)))
	e.raw(0x4C, 0x89, 0xC0) // mov rax, r8
	e.raw(0xE9)
	jDone := e.imm32Pos()

	e.patchRel(jFail, len(e.code))
	e.raw(0x48, 0xC7, 0xC0) // mov rax, 1
	e.imm32(1)
	e.patchRel(jDone, len(e.code))
	e.storeReg(0)
}

// linArchName: SYS 94 -> "amd64\0" (新分配在 VM 堆, 与引擎 GOARCH 一致)。
func (e *Encoder) linArchName() {
	e.raw(0x48, 0xC7, 0xC0) // mov rax, 6
	e.imm32(6)
	e.storeReg(0)
	e.emitMalloc()
	e.loadReg(0)
	e.raw(0x4C, 0x89, 0xFF) // mov rdi, r15
	e.raw(0x48, 0x01, 0xC7) // add rdi, rax
	e.raw(0xC7, 0x07)       // mov dword [rdi], "amd6"
	e.imm32(0x36646D61)
	e.raw(0xC6, 0x47, 0x04, 0x34) // mov byte [rdi+4], '4'
	e.raw(0xC6, 0x47, 0x05, 0x00) // mov byte [rdi+5], 0
}

// linMemInfo: SYS 95 -> {"total_kb":N,"free_kb":M} (sysinfo 系统调用)。
func (e *Encoder) linMemInfo() {
	// 清零 struct sysinfo, 系统调用失败时得到 0
	e.raw(0xBF) // mov edi, linSysinfo
	e.imm32(linSysinfo)
	e.raw(0x31, 0xC0)
	e.raw(0xB9)
	e.imm32(120)
	e.raw(0xF3, 0xAA) // rep stosb

	e.raw(0xBF) // mov edi, linSysinfo
	e.imm32(linSysinfo)
	e.raw(0xB8) // mov eax, 99 (SYS_sysinfo)
	e.imm32(99)
	e.raw(0x0F, 0x05)

	// total_kb = totalram * mem_unit / 1024
	e.linMovAbsRAX(linSysinfo + 32) // totalram
	e.raw(0x8B, 0x0C, 0x25)         // mov ecx, [mem_unit]
	e.imm32(linSysinfo + 104)
	e.raw(0x48, 0x0F, 0xAF, 0xC1) // imul rax, rcx
	e.raw(0x48, 0xC1, 0xE8, 0x0A) // shr rax, 10
	e.storeReg(0)
	e.emitITOA()
	e.storeReg(7) // R7 = total 数字串 (VM 地址)

	// 输出缓冲 64 字节
	e.raw(0x48, 0xC7, 0xC0) // mov rax, 64
	e.imm32(64)
	e.storeReg(0)
	e.emitMalloc()
	e.loadReg(0)
	e.storeReg(8)           // R8 = 结果 VM 地址
	e.raw(0x4C, 0x89, 0xFF) // mov rdi, r15
	e.raw(0x48, 0x01, 0xC7) // add rdi, rax

	e.linAppendLiteral(`{"total_kb":`)
	e.loadReg(7)
	e.emitStrCopy()
	e.linAppendLiteral(`,"free_kb":`)

	// free_kb = freeram * mem_unit / 1024
	e.linMovAbsRAX(linSysinfo + 40)
	e.raw(0x8B, 0x0C, 0x25)
	e.imm32(linSysinfo + 104)
	e.raw(0x48, 0x0F, 0xAF, 0xC1)
	e.raw(0x48, 0xC1, 0xE8, 0x0A)
	e.storeReg(0)
	e.emitITOA()
	e.loadReg(0)
	e.emitStrCopy()
	e.linAppendLiteral(`}`)
	e.raw(0xC6, 0x07, 0x00) // mov byte [rdi], 0
	e.loadReg(8)
	e.storeReg(0)
}

// linAppendLiteral: 把字面量字节写到 rdi 指向的位置并推进 rdi。
func (e *Encoder) linAppendLiteral(s string) {
	for i := 0; i < len(s); i++ {
		e.raw(0xC6, 0x47, byte(i), s[i]) // mov byte [rdi+i], s[i]
	}
	if len(s) > 0 {
		e.raw(0x48, 0x83, 0xC7, byte(len(s))) // add rdi, len
	}
}

// linIsAndroid: SYS 96 -> /system/build.prop 存在则 1, 否则 0。
func (e *Encoder) linIsAndroid() {
	const p = "/system/build.prop"
	for i := 0; i < len(p); i++ {
		e.raw(0xC6, 0x04, 0x25) // mov byte [abs32], imm8
		e.imm32(linAndroidPath + int32(i))
		e.raw(p[i])
	}
	e.raw(0xC6, 0x04, 0x25)
	e.imm32(linAndroidPath + int32(len(p)))
	e.raw(0x00)

	e.raw(0xBF) // mov edi, linAndroidPath
	e.imm32(linAndroidPath)
	e.raw(0x31, 0xF6) // xor esi, esi (F_OK = 0)
	e.raw(0xB8)       // mov eax, 21 (SYS_access)
	e.imm32(21)
	e.raw(0x0F, 0x05)
	e.raw(0x48, 0x85, 0xC0) // test rax, rax
	e.raw(0x0F, 0x94, 0xC0) // setz al  (只有返回值 == 0 才是存在)
	e.raw(0x0F, 0xB6, 0xC0) // movzx eax, al
	e.storeReg(0)
}
