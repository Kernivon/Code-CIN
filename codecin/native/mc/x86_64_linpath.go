package mc

// x86_64-linux 后端的路径字符串功能号: SYS 80 PATHJOIN / 81 PATHBASENAME /
// 82 PATHDIRNAME。
//
// 8.2.0 时这三个功能号只有 AArch64 后端有, x86-64 两个目标均缺; 这里按
// POSIX 语义 (与 Go filepath.Join / Base / Dir 的普通输入一致) 补齐在
// Linux 分支上。Windows 后端由 x86_64.go 的 winSyscalls 白名单挡住, 不受影响。

// linConstString: R0 = 新分配的 VM 字符串字面量 (内容 + NUL)。
func (e *Encoder) linConstString(s string) {
	e.raw(0x48, 0xC7, 0xC0) // mov rax, len+1
	e.imm32(int32(len(s) + 1))
	e.storeReg(0)
	e.emitMalloc()          // R0 = dst VM 地址
	e.loadReg(0)            // rax = dst
	e.raw(0x4C, 0x89, 0xFF) // mov rdi, r15
	e.raw(0x48, 0x01, 0xC7) // add rdi, rax
	for i := 0; i < len(s); i++ {
		e.raw(0xC6, 0x47, byte(i), s[i]) // mov byte [rdi+i], s[i]
	}
	e.raw(0xC6, 0x47, byte(len(s)), 0x00) // NUL
}

// linStrBasePtr: rsi = r15 + [regAddr(vmReg)] (字符串宿主基址)。
func (e *Encoder) linStrBasePtr(vmReg int) {
	e.raw(0x4C, 0x89, 0xFE) // mov rsi, r15
	e.raw(0x48, 0x03, 0x34, 0x25)
	e.imm32(regAddr(vmReg)) // add rsi, [R<vmReg>]
}

// linPathJoin: SYS 80 -> R0 = dir + "/" + name (dir 为空时只取 name)。
func (e *Encoder) linPathJoin() {
	e.loadReg(0)
	e.storeReg(7) // R7 = dir
	e.loadReg(1)
	e.storeReg(8) // R8 = name

	e.loadReg(7)
	e.emitStrlen()
	e.storeReg(9) // R9 = lenD
	e.loadReg(8)
	e.emitStrlen()
	e.storeReg(10) // R10 = lenN

	// 分配 lenD + lenN + 2
	e.loadReg(9)
	e.raw(0x48, 0x03, 0x04, 0x25) // add rax, [R10]
	e.imm32(regAddr(10))
	e.raw(0x48, 0x83, 0xC0, 0x02) // add rax, 2
	e.storeReg(0)
	e.emitMalloc() // R0 = dst
	e.loadReg(0)
	e.raw(0x4C, 0x89, 0xFF) // mov rdi, r15
	e.raw(0x48, 0x01, 0xC7) // add rdi, rax

	// dir 为空: 直接拷贝 name
	e.loadReg(9)
	e.raw(0x48, 0x85, 0xC0) // test rax, rax
	e.raw(0x0F, 0x84)
	jNoDir := e.imm32Pos()

	// 拷贝 dir (含 NUL), rdi 停在 NUL 处
	e.loadReg(7)
	e.emitStrCopy()

	// name 为空: 不补 '/' (与 filepath.Join 一致)
	e.loadReg(10)
	e.raw(0x48, 0x85, 0xC0) // test rax, rax
	e.raw(0x0F, 0x84)
	jNoName := e.imm32Pos()

	// dir 末尾已是 '/' 就不补
	e.raw(0x80, 0x7F, 0xFF, 0x2F) // cmp byte [rdi-1], '/'
	e.raw(0x0F, 0x84)
	jHasSlash := e.imm32Pos()
	e.raw(0xC6, 0x07, 0x2F) // mov byte [rdi], '/'
	e.raw(0x48, 0xFF, 0xC7) // inc rdi

	hadSlash := len(e.code)
	e.patchRel(jHasSlash, hadSlash)

	// 拷贝 name (含 NUL)
	e.loadReg(8)
	e.emitStrCopy()
	e.raw(0xE9)
	jDone1 := e.imm32Pos()

	noName := len(e.code)
	e.patchRel(jNoName, noName)
	e.raw(0xE9)
	jDone2 := e.imm32Pos()

	noDir := len(e.code)
	e.patchRel(jNoDir, noDir)
	e.loadReg(8)
	e.emitStrCopy()

	done := len(e.code)
	e.patchRel(jDone1, done)
	e.patchRel(jDone2, done)
	// R0 仍是 emitMalloc 给出的 dst
}

// linPathBasename: SYS 81 -> R0 = 路径最后一段。
func (e *Encoder) linPathBasename() {
	e.loadReg(0)
	e.storeReg(7) // R7 = path VM 地址
	e.emitStrlen()
	e.storeReg(8) // R8 = 原长度
	e.linStrBasePtr(7)
	e.loadReg(8)
	e.raw(0x48, 0x89, 0xC2) // mov rdx, rax (end 下标)

	// 去掉尾部 '/'
	stripLoop := len(e.code)
	e.raw(0x48, 0x85, 0xD2) // test rdx, rdx
	e.raw(0x0F, 0x84)
	jStripZero := e.imm32Pos()
	e.raw(0x80, 0x7C, 0x16, 0xFF, 0x2F) // cmp byte [rsi+rdx-1], '/'
	e.raw(0x0F, 0x85)
	jStripStop := e.imm32Pos()
	e.raw(0x48, 0xFF, 0xCA) // dec rdx
	e.raw(0xE9)
	e.imm32(int32(stripLoop - (len(e.code) + 4)))
	stripDone := len(e.code)
	e.patchRel(jStripZero, stripDone)
	e.patchRel(jStripStop, stripDone)

	// rdx == 0: 空路径或全是 '/'
	e.raw(0x48, 0x85, 0xD2) // test rdx, rdx
	e.raw(0x0F, 0x85)
	jHasBase := e.imm32Pos()
	// 原长度 0 -> "." ; 否则 (全 '/') -> "/"
	e.loadReg(8)
	e.raw(0x48, 0x85, 0xC0) // test rax, rax
	e.raw(0x0F, 0x84)
	jDot := e.imm32Pos()
	e.linConstString("/")
	e.raw(0xE9)
	jDoneSpecial := e.imm32Pos()
	dotAddr := len(e.code)
	e.patchRel(jDot, dotAddr)
	e.linConstString(".")
	specialDone := len(e.code)
	e.patchRel(jDoneSpecial, specialDone)
	e.raw(0xE9)
	jDone := e.imm32Pos()

	// 从后往前找最后一个 '/'
	hasBase := len(e.code)
	e.patchRel(jHasBase, hasBase)
	e.raw(0x48, 0x89, 0xD1) // mov rcx, rdx (i = end)
	scanLoop := len(e.code)
	e.raw(0x48, 0x85, 0xC9) // test rcx, rcx
	e.raw(0x0F, 0x84)
	jScanEnd := e.imm32Pos()
	e.raw(0x80, 0x7C, 0x0E, 0xFF, 0x2F) // cmp byte [rsi+rcx-1], '/'
	e.raw(0x0F, 0x84)
	jHit := e.imm32Pos()
	e.raw(0x48, 0xFF, 0xC9) // dec rcx
	e.raw(0xE9)
	e.imm32(int32(scanLoop - (len(e.code) + 4)))
	hitAddr := len(e.code)
	e.patchRel(jHit, hitAddr)
	// rcx = '/' 之后的下标 = 结果起点
	scanEnd := len(e.code)
	e.patchRel(jScanEnd, scanEnd)

	// len = rdx - rcx
	e.raw(0x48, 0x89, 0xD0) // mov rax, rdx
	e.raw(0x48, 0x29, 0xC8) // sub rax, rcx
	e.storeReg(9)           // R9 = len
	e.raw(0x48, 0x89, 0xC8) // mov rax, rcx
	e.storeReg(10)          // R10 = start
	e.loadReg(9)
	e.raw(0x48, 0xFF, 0xC0) // inc rax
	e.storeReg(0)
	e.emitMalloc() // R0 = dst
	e.loadReg(0)
	e.raw(0x4C, 0x89, 0xFF) // mov rdi, r15
	e.raw(0x48, 0x01, 0xC7) // add rdi, rax
	e.linStrBasePtr(7)
	e.loadReg(10)
	e.raw(0x48, 0x01, 0xC6) // add rsi, rax
	e.loadReg(9)
	e.raw(0x48, 0x89, 0xC1) // mov rcx, rax
	e.raw(0xF3, 0xA4)       // rep movsb
	e.raw(0xC6, 0x07, 0x00) // NUL
	done := len(e.code)
	e.patchRel(jDone, done)
}

// linPathDirname: SYS 82 -> R0 = 路径最后一个 '/' 之前的部分 ("x" -> ".")。
func (e *Encoder) linPathDirname() {
	e.loadReg(0)
	e.storeReg(7) // R7 = path VM 地址
	e.emitStrlen()
	e.storeReg(8) // R8 = 原长度
	e.linStrBasePtr(7)
	e.loadReg(8)
	e.raw(0x48, 0x89, 0xC2) // mov rdx, rax (end 下标)

	// 去掉尾部 '/'
	stripLoop := len(e.code)
	e.raw(0x48, 0x85, 0xD2) // test rdx, rdx
	e.raw(0x0F, 0x84)
	jStripZero := e.imm32Pos()
	e.raw(0x80, 0x7C, 0x16, 0xFF, 0x2F) // cmp byte [rsi+rdx-1], '/'
	e.raw(0x0F, 0x85)
	jStripStop := e.imm32Pos()
	e.raw(0x48, 0xFF, 0xCA) // dec rdx
	e.raw(0xE9)
	e.imm32(int32(stripLoop - (len(e.code) + 4)))
	stripDone := len(e.code)
	e.patchRel(jStripZero, stripDone)
	e.patchRel(jStripStop, stripDone)

	// rdx == 0: 空路径 -> "."; 全是 '/' -> "/"
	e.raw(0x48, 0x85, 0xD2) // test rdx, rdx
	e.raw(0x0F, 0x85)
	jHasContent := e.imm32Pos()
	e.loadReg(8)
	e.raw(0x48, 0x85, 0xC0) // test rax, rax
	e.raw(0x0F, 0x84)
	jDot := e.imm32Pos()
	e.linConstString("/")
	e.raw(0xE9)
	jDoneSpecial := e.imm32Pos()
	dotAddr := len(e.code)
	e.patchRel(jDot, dotAddr)
	e.linConstString(".")
	specialDone := len(e.code)
	e.patchRel(jDoneSpecial, specialDone)
	e.raw(0xE9)
	jDone := e.imm32Pos()

	hasContent := len(e.code)
	e.patchRel(jHasContent, hasContent)
	e.raw(0x48, 0x89, 0xD1) // mov rcx, rdx (i = end)
	scanLoop := len(e.code)
	e.raw(0x48, 0x85, 0xC9) // test rcx, rcx
	e.raw(0x0F, 0x84)
	jNoSlash := e.imm32Pos()
	e.raw(0x80, 0x7C, 0x0E, 0xFF, 0x2F) // cmp byte [rsi+rcx-1], '/'
	e.raw(0x0F, 0x84)
	jHit := e.imm32Pos()
	e.raw(0x48, 0xFF, 0xC9) // dec rcx
	e.raw(0xE9)
	e.imm32(int32(scanLoop - (len(e.code) + 4)))
	hitAddr := len(e.code)
	e.patchRel(jHit, hitAddr)
	e.raw(0x48, 0xFF, 0xC9) // dec rcx -> rcx = '/' 的下标 = 结果长度

	// 去掉结果末尾多余的 '/'
	trimLoop := len(e.code)
	e.raw(0x48, 0x83, 0xF9, 0x01) // cmp rcx, 1
	e.raw(0x0F, 0x8E)
	jTrimDone := e.imm32Pos()
	e.raw(0x80, 0x7C, 0x0E, 0xFF, 0x2F) // cmp byte [rsi+rcx-1], '/'
	e.raw(0x0F, 0x85)
	jTrimStop := e.imm32Pos()
	e.raw(0x48, 0xFF, 0xC9) // dec rcx
	e.raw(0xE9)
	e.imm32(int32(trimLoop - (len(e.code) + 4)))
	trimDone := len(e.code)
	e.patchRel(jTrimDone, trimDone)
	e.patchRel(jTrimStop, trimDone)

	// rcx == 0: 根目录 "/"
	e.raw(0x48, 0x85, 0xC9) // test rcx, rcx
	e.raw(0x0F, 0x84)
	jRoot := e.imm32Pos()
	// 拷贝 path[0:rcx]
	e.raw(0x48, 0x89, 0xC8) // mov rax, rcx
	e.storeReg(9)           // R9 = len
	e.raw(0x48, 0xFF, 0xC0) // inc rax
	e.storeReg(0)
	e.emitMalloc() // R0 = dst
	e.loadReg(0)
	e.raw(0x4C, 0x89, 0xFF) // mov rdi, r15
	e.raw(0x48, 0x01, 0xC7) // add rdi, rax
	e.linStrBasePtr(7)
	e.loadReg(9)
	e.raw(0x48, 0x89, 0xC1) // mov rcx, rax
	e.raw(0xF3, 0xA4)       // rep movsb
	e.raw(0xC6, 0x07, 0x00) // NUL
	e.raw(0xE9)
	jDoneNormal := e.imm32Pos()

	rootAddr := len(e.code)
	e.patchRel(jRoot, rootAddr)
	e.linConstString("/")
	normalDone := len(e.code)
	e.patchRel(jDoneNormal, normalDone)
	e.raw(0xE9)
	jEnd := e.imm32Pos()

	noSlash := len(e.code)
	e.patchRel(jNoSlash, noSlash)
	e.linConstString(".")

	done := len(e.code)
	e.patchRel(jDone, done)
	e.patchRel(jEnd, done)
}
