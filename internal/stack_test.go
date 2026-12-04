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
package internal

import (
	"strings"
	"testing"
)

func TestCFIStackTracker(t *testing.T) {
	tests := []struct {
		name          string
		initialOffset int
		lines         []string
		want          int
	}{
		{
			name:          "arm64 def_cfa_offset",
			initialOffset: 0,
			lines: []string{
				"\t.cfi_startproc",
				"\t.cfi_def_cfa_offset 16",
				"\t.cfi_def_cfa_offset 576",
				"\t.cfi_def_cfa_offset 0",
				"\t.cfi_endproc",
			},
			want: 576,
		},
		{
			name:          "amd64 subtracts return address",
			initialOffset: 8,
			lines: []string{
				"\t.cfi_startproc",
				"\t.cfi_def_cfa_offset 16",
				"\t.cfi_def_cfa_offset 128",
				"\t.cfi_def_cfa %rsp, 8",
				"\t.cfi_endproc",
			},
			want: 120,
		},
		{
			name:          "s390x subtracts caller save area",
			initialOffset: 160,
			lines: []string{
				"\t.cfi_startproc",
				"\t.cfi_def_cfa_offset 912",
				"\t.cfi_endproc",
			},
			want: 752,
		},
		{
			name:          "adjust_cfa_offset",
			initialOffset: 0,
			lines: []string{
				"\t.cfi_startproc",
				"\t.cfi_adjust_cfa_offset 64",
				"\t.cfi_adjust_cfa_offset 512",
				"\t.cfi_adjust_cfa_offset -576",
				"\t.cfi_endproc",
			},
			want: 576,
		},
		{
			name:          "def_cfa switching to frame pointer preserves max",
			initialOffset: 0,
			lines: []string{
				"\t.cfi_startproc",
				"\t.cfi_def_cfa_offset 640",
				"\t.cfi_def_cfa s0, 0",
				"\t.cfi_endproc",
			},
			want: 640,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tracker := NewCFIStackTracker(tc.initialOffset)
			for _, line := range tc.lines {
				if !tracker.Update(line) {
					t.Fatalf("expected CFI line %q to be handled", line)
				}
			}
			if got := tracker.Max(); got != tc.want {
				t.Fatalf("Max() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestCheckStackSize(t *testing.T) {
	if err := CheckStackSize("ok_fn", 792, 792); err != nil {
		t.Fatalf("unexpected error at exact limit: %v", err)
	}
	err := CheckStackSize("too_big", 808, 792)
	if err == nil {
		t.Fatalf("expected error when exceeding stack limit")
	}
	if !strings.Contains(err.Error(), "too_big") || !strings.Contains(err.Error(), "808") || !strings.Contains(err.Error(), "792") {
		t.Fatalf("unexpected error message: %v", err)
	}
}
