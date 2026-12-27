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
	"fmt"
	"regexp"
	"strconv"
)

const (
	// StackNosplitBase matches Go's internal/abi.StackNosplitBase:
	// the base maximum number of bytes a NOSPLIT leaf function can use
	// below SP without a stack split check.
	StackNosplitBase = 800

	// StackSmall matches Go's internal/abi.StackSmall:
	// leaf functions with a Go frame smaller than this are marked NOSPLIT
	// by the Go assembler and omit stack split checks.
	StackSmall = 128
)

var (
	cfiStartProcRegex       = regexp.MustCompile(`^\s+\.cfi_startproc\b`)
	cfiEndProcRegex         = regexp.MustCompile(`^\s+\.cfi_endproc\b`)
	cfiDefCFAOffsetRegex    = regexp.MustCompile(`^\s+\.cfi_def_cfa_offset\s+(-?\d+)`)
	cfiAdjustCFAOffsetRegex = regexp.MustCompile(`^\s+\.cfi_adjust_cfa_offset\s+(-?\d+)`)
	cfiDefCFARegex          = regexp.MustCompile(`^\s+\.cfi_def_cfa\s+[^,]+,\s*(-?\d+)`)
)

// CFIStackTracker tracks the maximum stack usage reported by CFI directives
// within a single function.
type CFIStackTracker struct {
	initialOffset int
	currentOffset int
	maxStackSize  int
}

// NewCFIStackTracker creates a tracker initialized with the architecture's
// entry CFA offset (e.g., 8 on amd64 for the pushed return address, 160 on
// s390x for the caller's register save area, and 0 on other architectures).
func NewCFIStackTracker(initialOffset int) CFIStackTracker {
	return CFIStackTracker{
		initialOffset: initialOffset,
		currentOffset: initialOffset,
	}
}

// Reset prepares the tracker for a new function.
func (c *CFIStackTracker) Reset() {
	c.currentOffset = c.initialOffset
	c.maxStackSize = 0
}

// Update inspects an assembly line for CFI directives and updates the tracked
// maximum stack size. It returns true if the line was handled as a CFI directive.
func (c *CFIStackTracker) Update(line string) bool {
	switch {
	case cfiStartProcRegex.MatchString(line), cfiEndProcRegex.MatchString(line):
		c.currentOffset = c.initialOffset
		return true
	case cfiDefCFAOffsetRegex.MatchString(line):
		m := cfiDefCFAOffsetRegex.FindStringSubmatch(line)
		if offset, err := strconv.Atoi(m[1]); err == nil {
			c.currentOffset = offset
			c.record()
		}
		return true
	case cfiAdjustCFAOffsetRegex.MatchString(line):
		m := cfiAdjustCFAOffsetRegex.FindStringSubmatch(line)
		if delta, err := strconv.Atoi(m[1]); err == nil {
			c.currentOffset += delta
			c.record()
		}
		return true
	case cfiDefCFARegex.MatchString(line):
		m := cfiDefCFARegex.FindStringSubmatch(line)
		if offset, err := strconv.Atoi(m[1]); err == nil {
			c.currentOffset = offset
			c.record()
		}
		return true
	default:
		return false
	}
}

func (c *CFIStackTracker) record() {
	if used := c.currentOffset - c.initialOffset; used > c.maxStackSize {
		c.maxStackSize = used
	}
}

// Max returns the maximum stack size observed via CFI directives.
func (c *CFIStackTracker) Max() int {
	return c.maxStackSize
}

// CheckStackSize returns an error if stackSize exceeds limit.
func CheckStackSize(functionName string, stackSize int, limit int) error {
	if stackSize > limit {
		return fmt.Errorf("function %s uses %d bytes of stack, exceeding the %d-byte limit", functionName, stackSize, limit)
	}
	return nil
}
