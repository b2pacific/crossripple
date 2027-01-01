package source

import (
	"encoding/binary"
	"testing"
	"unicode/utf16"
)

func TestDecode(t *testing.T) {
	const text = "class A { } // é 😀\n"
	little, big := []byte{0xff, 0xfe}, []byte{0xfe, 0xff}
	for _, u := range utf16.Encode([]rune(text)) {
		little, big = binary.LittleEndian.AppendUint16(little, u), binary.BigEndian.AppendUint16(big, u)
	}
	for what, tc := range map[string]struct{ in, want string }{
		"little":       {string(little), text},
		"big":          {string(big), text},
		"half a sign":  {string(little) + "x", text},
		"UTF-8":        {"\ufeff" + text, "\ufeff" + text},
		"UTF-32":       {"\xff\xfe\x00\x00a\x00\x00\x00", "\xff\xfe\x00\x00a\x00\x00\x00"},
		"only a mark":  {"\xff\xfe", "\xff\xfe"},
		"other binary": {"\x00\x01\x02\x03", "\x00\x01\x02\x03"},
		"empty":        {"", ""},
	} {
		if got := string(Decode([]byte(tc.in))); got != tc.want {
			t.Errorf("%s: %q, want %q", what, got, tc.want)
		}
	}
}
