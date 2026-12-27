package internal

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteGoAssemblyPreservesFileOnFormatError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "output.s")
	const original = "// previous output\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := WriteGoAssembly(path, "\x00\n"); err == nil {
		t.Fatal("expected a formatting error for a NUL byte")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != original {
		t.Errorf("output after formatting error = %q, want %q", got, original)
	}
}
