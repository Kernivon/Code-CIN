package mc

import (
	"encoding/binary"
	"fmt"

	"codecin-native/ir"
)

// AArch64 的 ELF 容器。
//
// 机器码先放, 静态数据按页对齐放在机器码之后: [ELF 头 + 1 个 PT_LOAD][代码]
// [对齐填充][静态数据][节表]。代码长度不再受 ELF 头到 dataBase 之间空隙的限制
// (此前上限 65416 字节, 稍大的程序就会报 "代码段超出上限")。序言搬运静态数据
// 用的是固定 4 条指令的 movImmFixed, 所以代码长度与 dataVAddr 无关, 可以两遍
// 编码确定布局: 先量代码, 再算出 dataVAddr, 再用它重新编码。
const a64EntryOff = ehdrSize + phdrSize // 0x78

func a64Align(v, a uint64) uint64 { return (v + a - 1) / a * a }

// WrapAArch64ELF 把 AArch64 机器码包装成可执行的 ELF64 (Linux)。
func WrapAArch64ELF(p *ir.Program, code []byte) ([]byte, error) {
	if len(code) == 0 {
		return nil, fmt.Errorf("aarch64: 代码为空")
	}
	// 反复量代码长度并重编码, 直到数据地址稳定 (实际上固定长度 movImmFixed
	// 让第二遍就收敛)。
	enc := code
	dataOff := uint64(0)
	for i := 0; ; i++ {
		want := a64Align(uint64(a64EntryOff+len(enc)), 0x1000)
		if want == dataOff {
			break
		}
		if i >= 8 {
			return nil, fmt.Errorf("aarch64: 代码布局未收敛")
		}
		dataOff = want
		next, err := encodeA64(p, &a8{tgt: a64Linux, dataVAddr: uint64(baseAddr) + dataOff})
		if err != nil {
			return nil, err
		}
		enc = next
	}
	code = enc

	end := dataOff + 0x1000
	for _, w := range p.DataWrites {
		if e := dataOff + uint64(w.Addr) + uint64(len(w.Data)); e > end {
			end = e
		}
	}
	img := make([]byte, end)
	copy(img[a64EntryOff:], code)
	for _, w := range p.DataWrites {
		copy(img[dataOff+uint64(w.Addr):], w.Data)
	}

	le := binary.LittleEndian
	copy(img[0:16], []byte{0x7F, 'E', 'L', 'F', 2, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	le.PutUint16(img[16:], 2)                            // ET_EXEC
	le.PutUint16(img[18:], 183)                          // EM_AARCH64
	le.PutUint32(img[20:], 1)                            // EV_CURRENT
	le.PutUint64(img[24:], uint64(baseAddr+a64EntryOff)) // e_entry
	le.PutUint64(img[32:], ehdrSize)                     // e_phoff
	le.PutUint32(img[48:], 0)                            // e_flags
	le.PutUint16(img[52:], ehdrSize)
	le.PutUint16(img[54:], phdrSize)
	le.PutUint16(img[56:], 1) // e_phnum

	ph := ehdrSize
	le.PutUint32(img[ph:], 1)                   // PT_LOAD
	le.PutUint32(img[ph+4:], 7)                 // PF_R|PF_W|PF_X
	le.PutUint64(img[ph+8:], 0)                 // p_offset
	le.PutUint64(img[ph+16:], uint64(baseAddr)) // p_vaddr
	le.PutUint64(img[ph+24:], uint64(baseAddr)) // p_paddr
	le.PutUint64(img[ph+32:], uint64(len(img))) // p_filesz
	le.PutUint64(img[ph+40:], uint64(len(img))) // p_memsz
	le.PutUint64(img[ph+48:], 0x1000)           // p_align

	// 代码/数据节表放在文件末尾 (不在 PT_LOAD 内)。
	return appendELFSections(img, len(img), []elfSectionSpec{
		{name: ".text", typ: 1, flags: 6, addr: uint64(baseAddr) + uint64(a64EntryOff), off: uint64(a64EntryOff), size: uint64(len(code)), align: 4},
		{name: ".data", typ: 1, flags: 3, addr: uint64(baseAddr) + dataOff, off: dataOff, size: end - dataOff, align: 8},
	}), nil
}

// CheckAArch64ELF 校验产物是 AArch64 ELF 且入口正确。
func CheckAArch64ELF(img []byte) error {
	if len(img) < a64EntryOff || string(img[:4]) != "\x7fELF" {
		return fmt.Errorf("不是 ELF")
	}
	le := binary.LittleEndian
	if m := le.Uint16(img[18:]); m != 183 {
		return fmt.Errorf("e_machine=%d, 期望 183 (AArch64)", m)
	}
	want := uint64(baseAddr + a64EntryOff)
	if e := le.Uint64(img[24:]); e != want {
		return fmt.Errorf("e_entry=%#x, 期望 %#x", e, want)
	}
	// 入口地址必须 4 字节对齐, 且入口处至少有 4 字节 (一条指令)。
	// 注意: 之前这里检查的是**指令字的低两位**, 那是个 bug —— A64 很多指令的
	// 低位属于 Rd/Rt 字段, 例如 ADD X21, SP, #0 = 0x910003F5 低两位就是 01。
	if uint64(a64EntryOff)%4 != 0 || (baseAddr+a64EntryOff)%4 != 0 {
		return fmt.Errorf("入口地址未 4 字节对齐: %#x", uint64(baseAddr+a64EntryOff))
	}
	if len(img) < a64EntryOff+4 {
		return fmt.Errorf("入口处不足一条指令")
	}
	return nil
}
