package source

import (
	"encoding/binary"
	"unicode/utf16"
)

// Decode turns a text in UTF-16, which older versions of Visual Studio write,
// into UTF-8. It leaves all others as they are.
func Decode(b []byte) []byte {
	var order binary.ByteOrder
	switch {
	case len(b) < 4: // no text
		return b
	case b[0] == 0xff && b[1] == 0xfe && (b[2] != 0 || b[3] != 0): // with two zeros, it is UTF-32
		order = binary.LittleEndian
	case b[0] == 0xfe && b[1] == 0xff:
		order = binary.BigEndian
	default:
		return b
	}
	b = b[2:]
	all := make([]uint16, len(b)/2)
	for i := range all {
		all[i] = order.Uint16(b[2*i:])
	}
	return []byte(string(utf16.Decode(all)))
}
