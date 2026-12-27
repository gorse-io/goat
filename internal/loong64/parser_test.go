package loong64

import (
	"strconv"
	"testing"
)

func TestRewriteReservedRegisterPreservesImmediates(t *testing.T) {
	cases := []struct {
		name string
		asm  string
		word string
		want string
	}{
		{
			name: "ld.d with si12=22",
			asm:  "ld.d $a0, $fp, 22",
			word: "28c05ac4",
			want: "28c05aa4",
		},
		{
			name: "st.b with si12=-10",
			asm:  "st.b $a0, $fp, -10",
			word: "293fdac4",
			want: "293fdaa4",
		},
		{
			name: "slli.d with ui6=22",
			asm:  "slli.d $fp, $a0, 22",
			word: "00415896",
			want: "00415895",
		},
		{
			name: "ldptr.d with offset 88 (si14=22)",
			asm:  "ldptr.d $fp, $sp, 88",
			word: "26005876",
			want: "26005875",
		},
		{
			name: "stptr.d with offset -40 (si14=-10)",
			asm:  "stptr.d $fp, $sp, -40",
			word: "27ffd876",
			want: "27ffd875",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := rewriteReservedRegister(tc.word, tc.asm)
			if err != nil {
				t.Fatalf("rewriteReservedRegister: %v", err)
			}
			gotVal, _ := strconv.ParseUint(got, 16, 32)
			wantVal, _ := strconv.ParseUint(tc.want, 16, 32)
			if gotVal != wantVal {
				t.Errorf("%s: got %08x, want %08x (bits[14:10] immediate corrupted)", tc.asm, gotVal, wantVal)
			}
		})
	}
}
