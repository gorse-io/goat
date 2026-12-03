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
package arm64

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/gorse-io/goat/internal"
	"github.com/klauspost/asmfmt"
)

const arm64FrameBaseOffset = 16

var (
	attributeLine = regexp.MustCompile(`^\s+\..+$`)
	nameLine      = regexp.MustCompile(`^\w+:.*$`)
	dataNameLine  = regexp.MustCompile(`^[.\w$]+:.*$`)
	labelLine     = regexp.MustCompile(`^\.\w+_\d+:.*$`)
	codeLine      = regexp.MustCompile(`^\s+\w+.+$`)
	jmpLine       = regexp.MustCompile(`^(b|b\.\w{2})\t\.\w+_\d+$`)

	symbolLine     = regexp.MustCompile(`^\w+\s+<\w+>:$`)
	dataLine       = regexp.MustCompile(`^\w+:\s+\w+\s+.+$`)
	adrpLine       = regexp.MustCompile(`^adrp\s+x([0-9]+), ([.A-Za-z_][.A-Za-z0-9_$]*)$`)
	lo12Line       = regexp.MustCompile(`^add\s+x([0-9]+), x([0-9]+), :lo12:([.A-Za-z_][.A-Za-z0-9_$]*)$`)
	spRegister     = regexp.MustCompile(`(?i)\b(?:w?sp)\b`)
	subSPImmLine   = regexp.MustCompile(`^sub\s+sp,\s*sp,\s*#([0-9]+)(?:,\s*lsl\s*#12)?$`)
	addSPImmLine   = regexp.MustCompile(`^add\s+sp,\s*sp,\s*#([0-9]+)(?:,\s*lsl\s*#12)?$`)
	spPreIdxLine   = regexp.MustCompile(`^(stp|str)\s+(.+),\s*\[sp,\s*#-([0-9]+)\]!$`)
	spPostIdxLine  = regexp.MustCompile(`^(ldp|ldr)\s+(.+),\s*\[sp\],\s*#([0-9]+)$`)
	spMemOffsetRef = regexp.MustCompile(`\[sp(?:,\s*#(-?[0-9]+))?\]`)
	addRegSPImm    = regexp.MustCompile(`^(add\s+x[0-9]+),\s*sp,\s*#([0-9]+)$`)

	registers    = []string{"R0", "R1", "R2", "R3", "R4", "R5", "R6", "R7"}
	fpRegisters  = []string{"F0", "F1", "F2", "F3", "F4", "F5", "F6", "F7"}
	dataSymbols  []internal.DataSymbol
	hoistedStack = make(map[string]int)
)

func dataSymbolName(name string) string {
	return internal.GoDataSymbolName(name)
}

func usesStackPointer(lines []internal.Line) bool {
	for _, line := range lines {
		if jmpLine.MatchString(line.Assembly) || adrpLine.MatchString(line.Assembly) || lo12Line.MatchString(line.Assembly) {
			continue
		}
		if spRegister.MatchString(line.Assembly) {
			return true
		}
	}
	return false
}

func init() {
	internal.RegisterTarget("arm64", internal.Target{
		GOARCH:      "arm64",
		BuildTags:   "//go:build !noasm && arm64\n",
		ClangTriple: "aarch64-linux-gnu",
		// R18 is the "platform register", reserved on the Apple platform.
		// See https://go.dev/doc/asm#arm64
		ClangOptions:       []string{"-ffixed-x18"},
		PreprocessAssembly: preprocessAssembly,
		ParseAssembly:      parseAssembly,
		ParseObjectDump:    parseObjectDump,
		GenerateGoAssembly: generateGoAssembly,
	})
}

func parseScaledImm(inst string, numStr string) (int, error) {
	v, err := strconv.Atoi(numStr)
	if err != nil {
		return 0, err
	}
	if strings.Contains(inst, "lsl #12") {
		v <<= 12
	}
	return v, nil
}

func arm64MemMaxOffset(mnemonic string, operands string) int {
	switch mnemonic {
	case "stp", "ldp":
		if strings.Contains(operands, "q") {
			return 1008
		}
		if strings.Contains(operands, "w") || strings.Contains(operands, "s") {
			return 252
		}
		return 504
	case "stur", "ldur", "sturb", "ldurb", "sturh", "ldurh":
		return 255
	case "strb", "ldrb", "ldrsb":
		return 4095
	case "strh", "ldrh", "ldrsh":
		return 8190
	case "str", "ldr":
		first := strings.TrimSpace(strings.Split(operands, ",")[0])
		if strings.HasPrefix(first, "q") {
			return 65520
		}
		if strings.HasPrefix(first, "w") || strings.HasPrefix(first, "s") {
			return 16380
		}
		return 32760
	default:
		return 4095
	}
}

// hoistFunctionStackFrame eliminates fixed-size `sub sp`/`add sp` and pre/post-indexed
// SP writebacks from an arm64 function and shifts all `[sp, #K]` / `add xD, sp, #K`
// offsets by +arm64FrameBaseOffset (16 bytes above Go's saved LR at 0(RSP)).
// That keeps Go's 0(RSP) (saved LR), -8(RSP) (saved FP), and pcsp intact throughout execution.
func hoistFunctionStackFrame(fnLines []string) ([]string, int, bool) {
	// Pass 1: find total prologue stack allocation and verify eligibility.
	cFrameSize := 0
	inPrologue := true
	hasSP := false
	for _, line := range fnLines {
		trimmed := strings.TrimSpace(line)
		if labelLine.MatchString(line) || attributeLine.MatchString(line) || !codeLine.MatchString(line) {
			if labelLine.MatchString(line) {
				inPrologue = false
			}
			continue
		}
		inst, _, _ := strings.Cut(trimmed, "//")
		inst = strings.TrimSpace(inst)
		if !spRegister.MatchString(inst) {
			if jmpLine.MatchString(inst) || strings.HasPrefix(inst, "cb") || strings.HasPrefix(inst, "tb") || inst == "ret" {
				inPrologue = false
			}
			continue
		}
		hasSP = true
		if m := subSPImmLine.FindStringSubmatch(inst); m != nil {
			if !inPrologue {
				return fnLines, 0, false
			}
			n, err := parseScaledImm(inst, m[1])
			if err != nil {
				return fnLines, 0, false
			}
			cFrameSize += n
		} else if m := spPreIdxLine.FindStringSubmatch(inst); m != nil {
			if !inPrologue {
				return fnLines, 0, false
			}
			n, err := strconv.Atoi(m[3])
			if err != nil {
				return fnLines, 0, false
			}
			cFrameSize += n
		} else if addSPImmLine.MatchString(inst) || spPostIdxLine.MatchString(inst) {
			inPrologue = false
		} else if spMemOffsetRef.MatchString(inst) || addRegSPImm.MatchString(inst) {
			// Checked for range in pass 2.
		} else {
			// Unknown SP manipulation (e.g. dynamic alloca / mov sp, xN).
			return fnLines, 0, false
		}
	}
	if !hasSP {
		return fnLines, 0, false
	}

	// Pass 2: rewrite SP instructions with exact tracked depth.
	out := make([]string, 0, len(fnLines))
	curDepth := 0
	for _, line := range fnLines {
		trimmed := strings.TrimSpace(line)
		if !codeLine.MatchString(line) || attributeLine.MatchString(line) {
			out = append(out, line)
			continue
		}
		inst, _, _ := strings.Cut(trimmed, "//")
		inst = strings.TrimSpace(inst)
		if inst == "ret" {
			if curDepth != 0 {
				return fnLines, 0, false
			}
			out = append(out, line)
			// Subsequent basic blocks (if any) belong to branches taken while frame is open.
			curDepth = cFrameSize
			continue
		}
		if !spRegister.MatchString(inst) {
			out = append(out, line)
			continue
		}
		if m := subSPImmLine.FindStringSubmatch(inst); m != nil {
			n, _ := parseScaledImm(inst, m[1])
			curDepth += n
			continue
		}
		if m := addSPImmLine.FindStringSubmatch(inst); m != nil {
			n, _ := parseScaledImm(inst, m[1])
			curDepth -= n
			if curDepth < 0 {
				return fnLines, 0, false
			}
			continue
		}
		if m := spPreIdxLine.FindStringSubmatch(inst); m != nil {
			n, _ := strconv.Atoi(m[3])
			curDepth += n
			newOff := arm64FrameBaseOffset + (cFrameSize - curDepth)
			if newOff < 0 || newOff > arm64MemMaxOffset(m[1], m[2]) {
				return fnLines, 0, false
			}
			out = append(out, fmt.Sprintf("\t%s\t%s, [sp, #%d]", m[1], m[2], newOff))
			continue
		}
		if m := spPostIdxLine.FindStringSubmatch(inst); m != nil {
			n, _ := strconv.Atoi(m[3])
			newOff := arm64FrameBaseOffset + (cFrameSize - curDepth)
			curDepth -= n
			if curDepth < 0 || newOff < 0 || newOff > arm64MemMaxOffset(m[1], m[2]) {
				return fnLines, 0, false
			}
			out = append(out, fmt.Sprintf("\t%s\t%s, [sp, #%d]", m[1], m[2], newOff))
			continue
		}
		shift := arm64FrameBaseOffset + (cFrameSize - curDepth)
		if m := addRegSPImm.FindStringSubmatch(inst); m != nil {
			orig, err := strconv.Atoi(m[2])
			if err != nil {
				return fnLines, 0, false
			}
			newOff := orig + shift
			if newOff < 0 || newOff > 4095 {
				return fnLines, 0, false
			}
			out = append(out, fmt.Sprintf("\t%s, sp, #%d", m[1], newOff))
			continue
		}
		if m := spMemOffsetRef.FindStringSubmatch(inst); m != nil {
			orig := 0
			if m[1] != "" {
				var err error
				orig, err = strconv.Atoi(m[1])
				if err != nil {
					return fnLines, 0, false
				}
			}
			newOff := orig + shift
			fields := strings.Fields(inst)
			mnemonic := fields[0]
			operands := strings.TrimSpace(strings.TrimPrefix(inst, mnemonic))
			if newOff < 0 || newOff > arm64MemMaxOffset(mnemonic, operands) {
				return fnLines, 0, false
			}
			rewritten := spMemOffsetRef.ReplaceAllString(inst, fmt.Sprintf("[sp, #%d]", newOff))
			out = append(out, "\t"+rewritten)
			continue
		}
		return fnLines, 0, false
	}
	return out, cFrameSize, true
}

func preprocessAssembly(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(string(raw), "\n")
	var out []string
	hoisted := make(map[string]int)

	inDataSection := false
	currentFunc := ""
	var fnBuf []string

	flushFunc := func() {
		if currentFunc == "" {
			return
		}
		rewritten, frameSize, ok := hoistFunctionStackFrame(fnBuf)
		if ok {
			hoisted[currentFunc] = frameSize
		}
		out = append(out, rewritten...)
		currentFunc = ""
		fnBuf = nil
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, ".section") {
			flushFunc()
			inDataSection = strings.Contains(trimmed, ".rodata") || strings.Contains(trimmed, ".data") || strings.Contains(trimmed, ".sdata")
			out = append(out, line)
			continue
		}
		if trimmed == ".text" {
			flushFunc()
			inDataSection = false
			out = append(out, line)
			continue
		}
		if strings.HasPrefix(trimmed, ".Lfunc_end") {
			flushFunc()
			out = append(out, line)
			continue
		}
		if !inDataSection && nameLine.MatchString(line) {
			name, _, _ := strings.Cut(line, ":")
			if !strings.HasPrefix(name, ".") {
				flushFunc()
				currentFunc = name
				out = append(out, line)
				continue
			}
		}
		if currentFunc != "" {
			fnBuf = append(fnBuf, line)
		} else {
			out = append(out, line)
		}
	}
	flushFunc()

	hoistedStack = hoisted
	return os.WriteFile(path, []byte(strings.Join(out, "\n")), 0o600)
}

func generateLine(line internal.Line) string {
	var builder strings.Builder
	if jmpLine.MatchString(line.Assembly) {
		splits := strings.Split(line.Assembly, "\t")
		instruction := strings.Map(func(r rune) rune {
			if r == '.' {
				return -1
			}
			return unicode.ToUpper(r)
		}, splits[0])
		label := splits[1][1:]
		fmt.Fprintf(&builder, "%s %s\n", instruction, label)
	} else if matches := adrpLine.FindStringSubmatch(line.Assembly); matches != nil {
		fmt.Fprintf(&builder, "	MOVD $%s<>(SB), R%s\n", dataSymbolName(matches[2]), matches[1])
	} else if lo12Line.MatchString(line.Assembly) {
		// The preceding ADRP is rewritten to load the full Go symbol address.
	} else {
		builder.WriteString("\t")
		fmt.Fprintf(&builder, "WORD $0x%v", line.Binary)
		builder.WriteString("\t// ")
		builder.WriteString(line.Assembly)
		builder.WriteString("\n")
	}
	return builder.String()
}

func parseAssembly(path string) (map[string][]internal.Line, map[string]int, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer func(file *os.File) {
		if err = file.Close(); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}(file)

	var (
		stackSizes   = make(map[string]int)
		functions    = make(map[string][]internal.Line)
		functionName string
		labelName    string
		dataName     string
		dataSection  bool
		data         []internal.DataSymbol
	)
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, ".section") {
			dataSection = strings.Contains(trimmed, ".rodata") || strings.Contains(trimmed, ".data") || strings.Contains(trimmed, ".sdata")
			if !dataSection {
				dataName = ""
			}
		} else if trimmed == ".text" {
			dataSection = false
			dataName = ""
		}
		if dataSection && dataNameLine.MatchString(line) {
			name, _, _ := strings.Cut(line, ":")
			dataName = dataSymbolName(name)
			continue
		}
		if parsed, ok, err := internal.ParseDataDirective(line, binary.LittleEndian); err != nil {
			return nil, nil, err
		} else if ok && dataName != "" {
			if len(data) > 0 && data[len(data)-1].Name == dataName {
				data[len(data)-1].Data = append(data[len(data)-1].Data, parsed...)
			} else {
				data = append(data, internal.DataSymbol{Name: dataName, Data: parsed})
			}
		} else if attributeLine.MatchString(line) {
			continue
		} else if nameLine.MatchString(line) {
			name, _, _ := strings.Cut(line, ":")
			if strings.HasPrefix(name, ".") {
				continue
			}
			if dataSection {
				dataName = name
			} else {
				functionName = name
				functions[functionName] = make([]internal.Line, 0)
				labelName = ""
			}
		} else if labelLine.MatchString(line) {
			labelName = strings.Split(line, ":")[0]
			labelName = labelName[1:]
			lines := functions[functionName]
			if len(lines) == 1 || lines[len(lines)-1].Assembly != "" {
				functions[functionName] = append(functions[functionName], internal.Line{Labels: []string{labelName}})
			} else {
				lines[len(lines)-1].Labels = append(lines[len(lines)-1].Labels, labelName)
			}
		} else if codeLine.MatchString(line) {
			asm, _, _ := strings.Cut(line, "//")
			asm = strings.TrimSpace(asm)
			if labelName == "" {
				functions[functionName] = append(functions[functionName], internal.Line{Assembly: asm})
			} else {
				lines := functions[functionName]
				if len(lines) > 0 {
					lines[len(lines)-1].Assembly = asm
				}
				labelName = ""
			}
		}
	}

	if err = scanner.Err(); err != nil {
		return nil, nil, err
	}
	dataSymbols = data
	return functions, stackSizes, nil
}

func parseObjectDump(dump string, functions map[string][]internal.Line) error {
	var (
		functionName string
		lineNumber   int
	)
	for i, line := range strings.Split(dump, "\n") {
		line = strings.TrimSpace(line)
		if symbolLine.MatchString(line) {
			functionName = strings.Split(line, "<")[1]
			functionName = strings.Split(functionName, ">")[0]
			lineNumber = 0
		} else if dataLine.MatchString(line) {
			data := strings.Split(line, ":")[1]
			data = strings.TrimSpace(data)
			splits := strings.Split(data, " ")
			var binary string
			for _, s := range splits {
				if s == "" || unicode.IsSpace(rune(s[0])) {
					break
				}
				binary = s
			}
			if lineNumber >= len(functions[functionName]) {
				return fmt.Errorf("%d: unexpected objectdump line: %s", i, line)
			}
			functions[functionName][lineNumber].Binary = binary
			lineNumber++
		}
	}
	return nil
}

func generateGoAssembly(buildTags string, header string, goAssemblyPath string, functions []internal.Function) error {
	// generate code
	var builder strings.Builder
	builder.WriteString(buildTags)
	builder.WriteString(header)
	builder.WriteString(internal.GenerateDataSymbols(dataSymbols, binary.LittleEndian))
	for _, function := range functions {
		resultSize := internal.SupportedTypes[function.Type]
		registerCount, fpRegisterCount, offset := 0, 0, 0
		var stack []internal.StackParameter
		var argsBuilder strings.Builder
		for _, param := range function.Parameters {
			sz := 8
			if !param.Pointer {
				sz = internal.SupportedTypes[param.Type]
			}
			if offset%sz != 0 {
				offset += sz - offset%sz
			}
			if !param.Pointer && (param.Type == "float" || param.Type == "double") {
				if fpRegisterCount < len(fpRegisters) {
					if param.Type == "float" {
						fmt.Fprintf(&argsBuilder, "\tFMOVS %s+%d(FP), %s\n", param.Name, offset, fpRegisters[fpRegisterCount])
					} else {
						fmt.Fprintf(&argsBuilder, "\tFMOVD %s+%d(FP), %s\n", param.Name, offset, fpRegisters[fpRegisterCount])
					}
					fpRegisterCount++
				} else {
					stack = append(stack, internal.StackParameter{FPOffset: offset, Parameter: param})
				}
			} else {
				if registerCount < len(registers) {
					if !param.Pointer && param.Type == "_Bool" {
						fmt.Fprintf(&argsBuilder, "	MOVBU %s+%d(FP), %s\n", param.Name, offset, registers[registerCount])
					} else {
						fmt.Fprintf(&argsBuilder, "	MOVD %s+%d(FP), %s\n", param.Name, offset, registers[registerCount])
					}
					registerCount++
				} else {
					stack = append(stack, internal.StackParameter{FPOffset: offset, Parameter: param})
				}
			}
			offset += sz
		}
		if offset%8 != 0 {
			offset += 8 - offset%8
		}
		cFrameSize, isHoisted := hoistedStack[function.Name]
		stackBase := 0
		if isHoisted {
			stackBase = arm64FrameBaseOffset + cFrameSize
		}
		stackOffset := stackBase
		if len(stack) > 0 {
			for _, arg := range stack {
				fmt.Fprintf(&argsBuilder, "\tMOVD %s+%d(FP), R8\n", arg.Name, arg.FPOffset)
				fmt.Fprintf(&argsBuilder, "\tMOVD R8, %d(RSP)\n", stackOffset)
				if arg.Pointer {
					stackOffset += 8
				} else {
					stackOffset += internal.SupportedTypes[arg.Type]
				}
			}
		}
		// Reserve a nonzero frame when the function body uses SP so the Go assembler
		// allocates a frame and protects the caller's FP.
		if usesStackPointer(function.Lines) {
			stackOffset = max(stackOffset, arm64FrameBaseOffset)
		}
		if stackOffset%8 != 0 {
			stackOffset += 8 - stackOffset%8
		}
		fmt.Fprintf(&builder, "\nTEXT ·%v(SB), $%d-%d\n",
			function.Name, stackOffset, offset+resultSize)
		builder.WriteString(argsBuilder.String())
		for _, line := range function.Lines {
			for _, label := range line.Labels {
				builder.WriteString(label)
				builder.WriteString(":\n")
			}
			if line.Assembly == "ret" {
				if function.Type != "void" {
					switch function.Type {
					case "int64_t", "long":
						fmt.Fprintf(&builder, "	MOVD R0, result+%d(FP)\n", offset)
					case "_Bool":
						fmt.Fprintf(&builder, "	MOVB R0, result+%d(FP)\n", offset)
					case "double":
						fmt.Fprintf(&builder, "\tFMOVD F0, result+%d(FP)\n", offset)
					case "float":
						fmt.Fprintf(&builder, "\tFMOVS F0, result+%d(FP)\n", offset)
					default:
						return fmt.Errorf("unsupported return type: %v", function.Type)
					}
				}
				builder.WriteString("\tRET\n")
			} else {
				builder.WriteString(generateLine(line))
			}
		}
	}

	// write file
	f, err := os.Create(goAssemblyPath)
	if err != nil {
		return err
	}
	defer func(f *os.File) {
		if err = f.Close(); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}(f)
	bytes, err := asmfmt.Format(strings.NewReader(builder.String()))
	if err != nil {
		return err
	}
	_, err = f.Write(bytes)
	return err
}
