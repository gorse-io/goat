// Copyright 2022 gorse Project Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/gorse-io/goat/internal"
)

func TestStackLimitAcrossClangTargets(t *testing.T) {
	clangPath := internal.GetClangPath()
	if _, err := exec.LookPath(clangPath); err != nil {
		t.Skipf("clang not found: %v", err)
	}

	targets := []struct {
		name      string
		extraArgs []string
	}{
		{name: "amd64"},
		{name: "arm64"},
		{name: "loong64"},
		{name: "riscv64", extraArgs: []string{"-march=rv64imafd"}},
		{name: "s390x", extraArgs: []string{"-fzvector"}},
	}

	tmpDir := t.TempDir()
	okSrc := filepath.Join(tmpDir, "ok.c")
	if err := os.WriteFile(okSrc, []byte(`
long ok_stack(long a) {
    volatile unsigned char buf[576];
    for (int i = 0; i < 576; i++) {
        buf[i] = (unsigned char)(a + i);
    }
    return (long)buf[575];
}
`), 0o600); err != nil {
		t.Fatal(err)
	}

	tooBigSrc := filepath.Join(tmpDir, "too_big.c")
	if err := os.WriteFile(tooBigSrc, []byte(`
long too_big_stack(long a) {
    volatile unsigned char buf[1024];
    for (int i = 0; i < 1024; i++) {
        buf[i] = (unsigned char)(a + i);
    }
    return (long)buf[1023];
}
`), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range targets {
		t.Run(tc.name, func(t *testing.T) {
			target, ok := internal.LookupTarget(tc.name)
			if !ok {
				t.Fatalf("target %s not registered", tc.name)
			}

			compileAndCheck := func(srcPath, funcName string) error {
				asmPath := filepath.Join(tmpDir, tc.name+"_"+funcName+".s")
				args := []string{
					"-S", "-target", target.ClangTriple, "-c", srcPath, "-o", asmPath,
					"-O0", "-fno-jump-tables", "-mllvm", "-inline-threshold=1000",
					"-fasynchronous-unwind-tables", "-fno-exceptions", "-fno-rtti", "-fno-builtin",
				}
				args = append(args, target.ClangOptions...)
				args = append(args, tc.extraArgs...)
				if _, err := internal.RunCommand(clangPath, args...); err != nil {
					t.Fatalf("clang failed for %s: %v", tc.name, err)
				}

				assembly, stackSizes, err := target.ParseAssembly(asmPath)
				if err != nil {
					t.Fatalf("ParseAssembly failed for %s: %v", tc.name, err)
				}
				lines := assembly[funcName]
				for i := range lines {
					lines[i].Binary = "00000000"
				}
				fn := internal.Function{
					Name:       funcName,
					Type:       "long",
					Parameters: []internal.Parameter{{Name: "a", ParameterType: internal.ParameterType{Type: "long"}}},
					Lines:      lines,
					StackSize:  stackSizes[funcName],
				}
				goAsmPath := filepath.Join(tmpDir, tc.name+"_"+funcName+"_go.s")
				return target.GenerateGoAssembly(target.BuildTags, "// test\n", goAsmPath, []internal.Function{fn})
			}

			if err := compileAndCheck(okSrc, "ok_stack"); err != nil {
				t.Fatalf("expected ok_stack to pass on %s, got: %v", tc.name, err)
			}
			err := compileAndCheck(tooBigSrc, "too_big_stack")
			if err == nil {
				t.Fatalf("expected too_big_stack to fail on %s, but it succeeded", tc.name)
			}
			if !strings.Contains(err.Error(), "too_big_stack") || !strings.Contains(err.Error(), "exceeding") {
				t.Fatalf("unexpected error on %s: %v", tc.name, err)
			}
		})
	}
}

func TestStackLimitPPC64LE(t *testing.T) {
	target, ok := internal.LookupTarget("ppc64le")
	if !ok {
		t.Fatal("ppc64le target not registered")
	}

	tmpDir := t.TempDir()
	runCase := func(name, asm string) error {
		asmPath := filepath.Join(tmpDir, name+".s")
		if err := os.WriteFile(asmPath, []byte(asm), 0o600); err != nil {
			t.Fatal(err)
		}
		assembly, stackSizes, err := target.ParseAssembly(asmPath)
		if err != nil {
			t.Fatalf("ParseAssembly failed: %v", err)
		}
		lines := assembly[name]
		for i := range lines {
			lines[i].Binary = "\x00\x00\x00\x00"
		}
		fn := internal.Function{
			Name:       name,
			Type:       "long",
			Parameters: []internal.Parameter{{Name: "a", ParameterType: internal.ParameterType{Type: "long"}}},
			Lines:      lines,
			StackSize:  stackSizes[name],
		}
		return target.GenerateGoAssembly(target.BuildTags, "// test\n", filepath.Join(tmpDir, name+"_go.s"), []internal.Function{fn})
	}

	okAsm := `	.text
ok_ppc:
.LFB0:
	.cfi_startproc
	stdu 1,-624(1)
.LCFI0:
	.cfi_def_cfa_offset 624
	addi 1,1,624
.LCFI1:
	.cfi_def_cfa_offset 0
	blr
	.cfi_endproc
.LFE0:
`
	if err := runCase("ok_ppc", okAsm); err != nil {
		t.Fatalf("expected ok_ppc to succeed, got: %v", err)
	}

	tooBigAsm := `	.text
big_ppc:
.LFB0:
	.cfi_startproc
	stdu 1,-832(1)
.LCFI0:
	.cfi_def_cfa_offset 832
	addi 1,1,832
.LCFI1:
	.cfi_def_cfa_offset 0
	blr
	.cfi_endproc
.LFE0:
`
	err := runCase("big_ppc", tooBigAsm)
	if err == nil {
		t.Fatal("expected big_ppc to fail stack limit check")
	}
	if !strings.Contains(err.Error(), "big_ppc") || !strings.Contains(err.Error(), "exceeding") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestTranslateRejectsOversizedStack(t *testing.T) {
	target, ok := internal.LookupTarget(runtime.GOARCH)
	if !ok {
		t.Skipf("host target %s not supported", runtime.GOARCH)
	}
	if _, err := exec.LookPath(internal.GetClangPath()); err != nil {
		t.Skipf("clang not found: %v", err)
	}
	if _, err := exec.LookPath(internal.GetObjdumpPath(target)); err != nil {
		t.Skipf("objdump not found: %v", err)
	}

	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "overflow.c")
	if err := os.WriteFile(srcPath, []byte(`
long overflow_stack(long a) {
    volatile unsigned char buf[4096];
    for (int i = 0; i < 4096; i++) {
        buf[i] = (unsigned char)(a + i);
    }
    return (long)buf[4095];
}
`), 0o600); err != nil {
		t.Fatal(err)
	}

	unit := internal.NewTranslateUnit(srcPath, tmpDir, target, "-O0")
	err := unit.Translate()
	if err == nil {
		t.Fatal("expected Translate to fail for 4096-byte stack frame")
	}
	if !strings.Contains(err.Error(), "overflow_stack") || !strings.Contains(err.Error(), "exceeding") {
		t.Fatalf("unexpected Translate error: %v", err)
	}
}
