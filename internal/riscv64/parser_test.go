package riscv64

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseAssemblyLeadingLabel(t *testing.T) {
	asm := `.text
foo:
.LBB0_0:
	ret
`
	path := filepath.Join(t.TempDir(), "leading_label.s")
	if err := os.WriteFile(path, []byte(asm), 0o600); err != nil {
		t.Fatal(err)
	}
	funcs, _, err := parseAssembly(path)
	if err != nil {
		t.Fatalf("parseAssembly: %v", err)
	}
	if len(funcs["foo"]) != 1 || len(funcs["foo"][0].Labels) != 1 || funcs["foo"][0].Labels[0] != "LBB0_0" {
		t.Fatalf("unexpected parsed lines: %+v", funcs["foo"])
	}
}
