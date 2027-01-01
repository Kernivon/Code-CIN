package mc

import (
	"encoding/binary"
	"fmt"

	"codecin-native/ir"
)

const (
	ehdrSize = 0x40
	phdrSize = 0x38
	entryOff = ehdrSize + phdrSize // 0x78
)

// WrapELF 把机器码 + 程序数据包装成可执行的 ELF64 (Linux, x86-64)。
//
// 布局: [ELF 头 + 1 个 PT_LOAD][跳转桩][寄存器组/标志][数据段][机器码]。
// IR 数据地址 A 落在虚地址 dataBase+A。
//
// x86-64 寄存器组用绝对地址 dataAddr 寻址, 机器码必须避开
// [dataAddr, dataBase+静态数据结尾) 这段被运行期使用的内存。此前代码紧跟
// ELF 头 (0x400078), 到 dataAddr 只有 8072 字节; 稍大的程序 (例如多条
// path_join/basename/dirname 内联展开) 就会让机器码与寄存器区重叠。
// 现在入口放一段 7 字节跳转桩, 机器码放到静态数据之后按页对齐的位置,
// 文件仍然只有一个 RWX PT_LOAD。
func WrapELF(p *ir.Program, code []byte) []byte {
	if len(code) == 0 {
		return nil
	}
	dataOff := dataBase - baseAddr
	regOff := dataAddr - baseAddr
	end := regOff + regCount*8
	if flags := regOff + flagOff + 8; flags > end {
		end = flags
	}
	if buf := dataOff + itoaBuf + 64; buf > end {
		end = buf
	}
	if dataOff > end {
		end = dataOff
	}
	for _, w := range p.DataWrites {
		if e := dataOff + w.Addr + len(w.Data); e > end {
			end = e
		}
	}
	codeOff := (end + 0xFFF) &^ 0xFFF
	img := make([]byte, codeOff+len(code))
	// 入口跳转桩: mov eax, imm32; jmp rax。
	entry := uint32(baseAddr + codeOff)
	tramp := []byte{0xB8, byte(entry), byte(entry >> 8), byte(entry >> 16), byte(entry >> 24), 0xFF, 0xE0}
	if entryOff+len(tramp) > len(img) {
		return nil
	}
	copy(img[entryOff:], tramp)
	copy(img[codeOff:], code)
	for _, w := range p.DataWrites {
		copy(img[dataOff+w.Addr:], w.Data)
	}

	// e_ident
	copy(img[0:16], []byte{0x7F, 'E', 'L', 'F', 2, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	le := binary.LittleEndian
	le.PutUint16(img[16:], 2)                         // ET_EXEC
	le.PutUint16(img[18:], 62)                        // EM_X86_64
	le.PutUint32(img[20:], 1)                         // EV_CURRENT
	le.PutUint64(img[24:], uint64(baseAddr+entryOff)) // e_entry
	le.PutUint64(img[32:], ehdrSize)                  // e_phoff
	le.PutUint64(img[40:], 0)                         // e_shoff
	le.PutUint32(img[48:], 0)                         // e_flags
	le.PutUint16(img[52:], ehdrSize)                  // e_ehsize
	le.PutUint16(img[54:], phdrSize)                  // e_phentsize
	le.PutUint16(img[56:], 1)                         // e_phnum
	le.PutUint16(img[58:], 0)                         // e_shentsize
	le.PutUint16(img[60:], 0)                         // e_shnum
	le.PutUint16(img[62:], 0)                         // e_shstrndx

	ph := ehdrSize
	le.PutUint32(img[ph:], 1)                   // PT_LOAD
	le.PutUint32(img[ph+4:], 7)                 // PF_R|PF_W|PF_X
	le.PutUint64(img[ph+8:], 0)                 // p_offset
	le.PutUint64(img[ph+16:], uint64(baseAddr)) // p_vaddr
	le.PutUint64(img[ph+24:], uint64(baseAddr)) // p_paddr
	le.PutUint64(img[ph+32:], uint64(len(img))) // p_filesz
	le.PutUint64(img[ph+40:], uint64(len(img))) // p_memsz
	le.PutUint64(img[ph+48:], 0x1000)           // p_align

	// 追加节表 (不在 PT_LOAD 内), 让 `file` 不再报 "no section header"。
	// SHF_ALLOC|SHF_EXECINSTR = 6, SHF_ALLOC|SHF_WRITE = 3, SHT_PROGBITS = 1。
	dataEnd := dataOff
	for _, w := range p.DataWrites {
		if e := dataOff + w.Addr + len(w.Data); e > dataEnd {
			dataEnd = e
		}
	}
	if dataEnd < dataOff+0x1000 {
		dataEnd = dataOff + 0x1000
	}
	return appendELFSections(img, len(img), []elfSectionSpec{
		{name: ".text", typ: 1, flags: 6, addr: uint64(baseAddr + codeOff), off: uint64(codeOff), size: uint64(len(code)), align: 16},
		{name: ".data", typ: 1, flags: 3, addr: uint64(baseAddr) + uint64(dataOff), off: uint64(dataOff), size: uint64(dataEnd - dataOff), align: 8},
	})
}

// Entry 返回代码段入口的虚拟地址 (供测试校验)。
func Entry() uint64 { return uint64(baseAddr + entryOff) }

// CheckELF 校验产物是 x86-64 ELF 且入口正确。
func CheckELF(img []byte) error {
	if len(img) < entryOff || string(img[:4]) != "\x7fELF" {
		return fmt.Errorf("不是 ELF")
	}
	le := binary.LittleEndian
	if machine := le.Uint16(img[18:]); machine != 62 {
		return fmt.Errorf("e_machine=%d, 期望 62", machine)
	}
	if entry := le.Uint64(img[24:]); entry != Entry() {
		return fmt.Errorf("e_entry=%#x, 期望 %#x", entry, Entry())
	}
	return nil
}
