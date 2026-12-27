package internal

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestParseDataDirectiveByteOrder(t *testing.T) {
	for _, tt := range []struct {
		line        string
		little, big []byte
	}{
		{".byte -1, 2", []byte{0xff, 2}, []byte{0xff, 2}},
		{".short 0x1234, -2", []byte{0x34, 0x12, 0xfe, 0xff}, []byte{0x12, 0x34, 0xff, 0xfe}},
		{".long 0x01020304", []byte{4, 3, 2, 1}, []byte{1, 2, 3, 4}},
		{".quad 0x0102030405060708", []byte{8, 7, 6, 5, 4, 3, 2, 1}, []byte{1, 2, 3, 4, 5, 6, 7, 8}},
	} {
		for order, want := range map[binary.AppendByteOrder][]byte{
			binary.LittleEndian: tt.little,
			binary.BigEndian:    tt.big,
		} {
			got, ok, err := ParseDataDirective(tt.line, order)
			if err != nil || !ok || !bytes.Equal(got, want) {
				t.Errorf("ParseDataDirective(%q, %v) = (%x, %v, %v), want (%x, true, nil)", tt.line, order, got, ok, err, want)
			}
		}
	}
}
