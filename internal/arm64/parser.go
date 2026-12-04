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

var (
	attributeLine = regexp.MustCompile(`^\s+\..+$`)
	nameLine      = regexp.MustCompile(`^\w+:.*$`)
	dataNameLine  = regexp.MustCompile(`^[.\w$]+:.*$`)
	labelLine     = regexp.MustCompile(`^\.\w+_\d+:.*$`)
	codeLine      = regexp.MustCompile(`^\s+\w+.+$`)
	jmpLine       = regexp.MustCompile(`^(b|b\.\w{2})\t\.\w+_\d+$`)

	symbolLine = regexp.MustCompile(`^\w+\s+<\w+>:$`)
	dataLine   = regexp.MustCompile(`^\w+:\s+\w+\s+.+$`)
	adrpLine   = regexp.MustCompile(`^adrp\s+x([0-9]+), ([.A-Za-z_][.A-Za-z0-9_$]*)$`)
	lo12Line   = regexp.MustCompile(`^add\s+x([0-9]+), x([0-9]+), :lo12:([.A-Za-z_][.A-Za-z0-9_$]*)$`)
	spRegister = regexp.MustCompile(`(?i)\b(?:w?sp)\b`)

	subSPImmLine      = regexp.MustCompile(`^sub\s+sp,\s*sp,\s*#(0x[0-9a-fA-F]+|[0-9]+)(?:,\s*lsl\s*#([0-9]+))?$`)
	addSPImmLine      = regexp.MustCompile(`^add\s+sp,\s*sp,\s*#(0x[0-9a-fA-F]+|[0-9]+)(?:,\s*lsl\s*#([0-9]+))?$`)
	subRegSPImmLine   = regexp.MustCompile(`^sub\s+(x[0-9]+),\s*sp,\s*#(0x[0-9a-fA-F]+|[0-9]+)(?:,\s*lsl\s*#([0-9]+))?$`)
	andSPRegMaskLine  = regexp.MustCompile(`^and\s+sp,\s*(x[0-9]+),\s*#(0x[0-9a-fA-F]+|-?[0-9]+)$`)
	preIndexNegSPLine = regexp.MustCompile(`\[sp,\s*#-(0x[0-9a-fA-F]+|[0-9]+)\]!`)
	postIndexSPLine   = regexp.MustCompile(`\[sp\],\s*#(0x[0-9a-fA-F]+|[0-9]+)$`)
	movFPToSPLine     = regexp.MustCompile(`^mov\s+sp,\s*x29$`)

	registers   = []string{"R0", "R1", "R2", "R3", "R4", "R5", "R6", "R7"}
	fpRegisters = []string{"F0", "F1", "F2", "F3", "F4", "F5", "F6", "F7"}
	dataSymbols []internal.DataSymbol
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

func parseShiftedImm(valStr, shiftStr string) int {
	n, err := strconv.ParseInt(valStr, 0, 64)
	if err != nil || n < 0 {
		return 0
	}
	if shiftStr != "" {
		if shift, err := strconv.Atoi(shiftStr); err == nil && shift > 0 {
			n <<= shift
		}
	}
	return int(n)
}

func estimateStackUsage(lines []internal.Line) int {
	depth, maxDepth := 0, 0
	pendingSub := make(map[string]int)
	for _, line := range lines {
		asm := line.Assembly
		switch {
		case subSPImmLine.MatchString(asm):
			m := subSPImmLine.FindStringSubmatch(asm)
			depth += parseShiftedImm(m[1], m[2])
		case addSPImmLine.MatchString(asm):
			m := addSPImmLine.FindStringSubmatch(asm)
			depth = max(0, depth-parseShiftedImm(m[1], m[2]))
		case subRegSPImmLine.MatchString(asm):
			m := subRegSPImmLine.FindStringSubmatch(asm)
			pendingSub[m[1]] = parseShiftedImm(m[2], m[3])
		case andSPRegMaskLine.MatchString(asm):
			m := andSPRegMaskLine.FindStringSubmatch(asm)
			if n, ok := pendingSub[m[1]]; ok {
				depth += n
				delete(pendingSub, m[1])
			}
			if mask, err := strconv.ParseUint(m[2], 0, 64); err == nil {
				align := int(^mask + 1)
				if align > 16 {
					depth += align - 16
				}
			} else if signedMask, err := strconv.ParseInt(m[2], 0, 64); err == nil && signedMask < 0 {
				align := int(-signedMask)
				if align > 16 {
					depth += align - 16
				}
			}
		case preIndexNegSPLine.MatchString(asm):
			m := preIndexNegSPLine.FindStringSubmatch(asm)
			depth += parseShiftedImm(m[1], "")
		case postIndexSPLine.MatchString(asm):
			m := postIndexSPLine.FindStringSubmatch(asm)
			depth = max(0, depth-parseShiftedImm(m[1], ""))
		case movFPToSPLine.MatchString(asm):
			depth = min(depth, 16)
		}
		if depth > maxDepth {
			maxDepth = depth
		}
	}
	return maxDepth
}

func init() {
	internal.RegisterTarget("arm64", internal.Target{
		GOARCH:      "arm64",
		BuildTags:   "//go:build !noasm && arm64\n",
		ClangTriple: "aarch64-linux-gnu",
		// R18 is the "platform register", reserved on the Apple platform.
		// See https://go.dev/doc/asm#arm64
		ClangOptions:       []string{"-ffixed-x18"},
		ParseAssembly:      parseAssembly,
		ParseObjectDump:    parseObjectDump,
		GenerateGoAssembly: generateGoAssembly,
	})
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
		cfi          = internal.NewCFIStackTracker(0)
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
		} else if cfi.Update(line) {
			if functionName != "" && cfi.Max() > stackSizes[functionName] {
				stackSizes[functionName] = cfi.Max()
			}
			continue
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
				cfi.Reset()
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
	for name, lines := range functions {
		if spSize := estimateStackUsage(lines); spSize > stackSizes[name] {
			stackSizes[name] = spSize
		}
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
		stackOffset := 0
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
			stackOffset = max(stackOffset, 16)
		}
		if stackOffset%8 != 0 {
			stackOffset += 8 - stackOffset%8
		}
		goFrame := 0
		if stackOffset > 0 {
			goFrame = stackOffset + 8
			switch goFrame % 16 {
			case 8:
				goFrame += 8
			case 0:
				goFrame += 16
			}
		}
		uncheckedStack := function.StackSize
		if goFrame < internal.StackSmall {
			uncheckedStack += goFrame
		}
		if err := internal.CheckStackSize(function.Name, uncheckedStack, internal.StackNosplitBase-8); err != nil {
			return err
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
