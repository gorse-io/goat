package amd64

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/gorse-io/goat/internal"
)

func TestGenerateGoAssemblyMultipleReturnsWithStackArgs(t *testing.T) {
	params := make([]internal.Parameter, 0, 7)
	for i := 1; i <= 7; i++ {
		params = append(params, internal.Parameter{
			Name:          "x" + string(rune('0'+i)),
			ParameterType: internal.ParameterType{Type: "long"},
		})
	}
	fn := internal.Function{
		Name:       "sum_early",
		Type:       "long",
		Parameters: params,
		Lines: []internal.Line{
			{Assembly: "je	.LBB0_1"},
			{Assembly: "retq"},
			{Labels: []string{"LBB0_1"}, Assembly: "retq"},
		},
	}

	dir := t.TempDir()
	asmPath := filepath.Join(dir, "sum_early.s")
	if err := generateGoAssembly("//go:build amd64\n", "", asmPath, []internal.Function{fn}); err != nil {
		t.Fatalf("generateGoAssembly: %v", err)
	}

	cmd := exec.Command("go", "tool", "asm", "-o", filepath.Join(dir, "sum_early.o"), asmPath)
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH=amd64")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go tool asm failed: %v\n%s", err, out)
	}
}
