package mc

import "encoding/binary"

// elfSectionSpec 描述一个需要写进 ELF 节表的节。
type elfSectionSpec struct {
	name  string
	typ   uint32
	flags uint64
	addr  uint64
	off   uint64
	size  uint64
	align uint64
}

// appendELFSections 在已加载映像 (loadSize 字节) 之后追加最小节表:
// NULL / .text / .data / .shstrtab, 并回填 ELF 头的节表字段。
//
// 这些最小 ELF 只有一个 RWX PT_LOAD, 原本节表为空, 于是 `file` 等工具会把
// 产物识别成 "ELF 64-bit ... statically linked, no section header"。节表放在
// 文件末尾且不属于 PT_LOAD, p_filesz/p_memsz 保持 loadSize, 不改变运行时布局。
func appendELFSections(img []byte, loadSize int, secs []elfSectionSpec) []byte {
	if loadSize <= 0 || loadSize > len(img) {
		return img
	}
	shstr := []byte{0}
	nameOff := make([]uint32, len(secs))
	for i, s := range secs {
		nameOff[i] = uint32(len(shstr))
		shstr = append(shstr, s.name...)
		shstr = append(shstr, 0)
	}
	shstrName := uint32(len(shstr))
	shstr = append(shstr, ".shstrtab\x00"...)

	shnum := 1 + len(secs) + 1
	shoff := (uint64(loadSize) + 7) &^ 7
	shstrOff := shoff + uint64(shnum)*64
	total := shstrOff + uint64(len(shstr))
	out := make([]byte, total)
	copy(out, img[:loadSize])
	copy(out[shstrOff:], shstr)

	le := binary.LittleEndian
	putSh := func(idx int, name uint32, typ uint32, flags, addr, off, size, align uint64) {
		p := shoff + uint64(idx)*64
		le.PutUint32(out[p:], name)
		le.PutUint32(out[p+4:], typ)
		le.PutUint64(out[p+8:], flags)
		le.PutUint64(out[p+16:], addr)
		le.PutUint64(out[p+24:], off)
		le.PutUint64(out[p+32:], size)
		le.PutUint64(out[p+48:], align)
	}
	for i, s := range secs {
		align := s.align
		if align == 0 {
			align = 1
		}
		putSh(1+i, nameOff[i], s.typ, s.flags, s.addr, s.off, s.size, align)
	}
	// SHT_STRTAB = 3
	putSh(len(secs)+1, shstrName, 3, 0, 0, shstrOff, uint64(len(shstr)), 1)

	le.PutUint64(out[40:], shoff) // e_shoff
	le.PutUint16(out[58:], 64)    // e_shentsize
	le.PutUint16(out[60:], uint16(shnum))
	le.PutUint16(out[62:], uint16(shnum-1)) // e_shstrndx
	return out
}
