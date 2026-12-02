package ppc64le

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/gorse-io/goat/internal"
)

func TestGenerateGoAssemblyErrorsWhenR30Unreplaceable(t *testing.T) {
	lines := make([]internal.Line, 0, 18)
	for reg := 14; reg <= 30; reg++ {
		lines = append(lines, internal.Line{
			Assembly: fmt.Sprintf("add r%d,r%d,r3", reg, reg),
			Binary:   "\x14\x1a\xce\x7f",
		})
	}
	lines = append(lines, internal.Line{Assembly: "blr", Binary: "\x20\x00\x80\x4e"})

	fn := internal.Function{
		Name:  "exhaust_regs",
		Type:  "void",
		Lines: lines,
	}

	outPath := filepath.Join(t.TempDir(), "exhaust_regs.s")
	err := generateGoAssembly("//go:build ppc64le\n", "", outPath, []internal.Function{fn})
	if err == nil {
		t.Fatal("expected error when r30 is used and no free callee-saved register (r14..r29) is available, got nil")
	}
}
