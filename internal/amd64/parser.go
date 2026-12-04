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
package amd64

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"regexp"
	"slices"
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

	symbolLine              = regexp.MustCompile(`^\w+\s+<\w+>:$`)
	dataLine                = regexp.MustCompile(`^\w+:\s+\w+\s+.+$`)
	leaqRIPLine             = regexp.MustCompile(`^leaq\s+([.A-Za-z_$][A-Za-z0-9_.$]*)\(%rip\), %([a-z0-9]+)(?:\s+#.*)?$`)
	ripRelativeDataLoadLine = regexp.MustCompile(`^([a-z0-9]+)\s+(\.[A-Za-z0-9_.$]+)\(%rip\), %([a-z0-9]+)(?:\s+#.*)?$`)
	subRSPImmLine           = regexp.MustCompile(`^subq\s+\$(0x[0-9a-fA-F]+|[0-9]+),\s*%rsp(?:\s+#.*)?$`)
	addRSPImmLine           = regexp.MustCompile(`^addq\s+\$(-?(?:0x[0-9a-fA-F]+|[0-9]+)),\s*%rsp(?:\s+#.*)?$`)
	andRSPImmLine           = regexp.MustCompile(`^andq\s+\$(-(?:0x[0-9a-fA-F]+|[0-9]+)),\s*%rsp(?:\s+#.*)?$`)
	pushqLine               = regexp.MustCompile(`^pushq\s+`)
	popqLine                = regexp.MustCompile(`^popq\s+`)
	movRBPToRSPLine         = regexp.MustCompile(`^movq\s+%rbp,\s*%rsp(?:\s+#.*)?$`)
	leaveqLine              = regexp.MustCompile(`^leaveq?(?:\s+#.*)?$`)

	registers    = []string{"DI", "SI", "DX", "CX", "R8", "R9"}
	xmmRegisters = []string{"X0", "X1", "X2", "X3", "X4", "X5", "X6", "X7"}
	dataSymbols  []internal.DataSymbol
)

func amd64Register(reg string) string {
	reg = strings.TrimPrefix(reg, "%")
	if strings.HasPrefix(reg, "xmm") {
		return "X" + strings.TrimPrefix(reg, "xmm")
	}
	if strings.HasPrefix(reg, "ymm") {
		return "Y" + strings.TrimPrefix(reg, "ymm")
	}
	if strings.HasPrefix(reg, "zmm") {
		return "Z" + strings.TrimPrefix(reg, "zmm")
	}
	switch reg {
	case "rax", "eax", "ax", "al":
		return "AX"
	case "rbx", "ebx", "bx", "bl":
		return "BX"
	case "rcx", "ecx", "cx", "cl":
		return "CX"
	case "rdx", "edx", "dx", "dl":
		return "DX"
	case "rsi", "esi", "si", "sil":
		return "SI"
	case "rdi", "edi", "di", "dil":
		return "DI"
	case "rbp", "ebp", "bp", "bpl":
		return "BP"
	case "rsp", "esp", "sp", "spl":
		return "SP"
	case "r8", "r8d", "r8w", "r8b":
		return "R8"
	case "r9", "r9d", "r9w", "r9b":
		return "R9"
	case "r10", "r10d", "r10w", "r10b":
		return "R10"
	case "r11", "r11d", "r11w", "r11b":
		return "R11"
	case "r12", "r12d", "r12w", "r12b":
		return "R12"
	case "r13", "r13d", "r13w", "r13b":
		return "R13"
	case "r14", "r14d", "r14w", "r14b":
		return "R14"
	case "r15", "r15d", "r15w", "r15b":
		return "R15"
	default:
		return strings.ToUpper(reg)
	}
}

func dataSymbolName(name string) string {
	return internal.GoDataSymbolName(name)
}

func estimateStackUsage(lines []internal.Line) int {
	depth, maxDepth := 0, 0
	for _, line := range lines {
		asm := line.Assembly
		switch {
		case pushqLine.MatchString(asm):
			depth += 8
		case popqLine.MatchString(asm):
			depth = max(0, depth-8)
		case subRSPImmLine.MatchString(asm):
			m := subRSPImmLine.FindStringSubmatch(asm)
			if n, err := strconv.ParseInt(m[1], 0, 64); err == nil && n > 0 {
				depth += int(n)
			}
		case addRSPImmLine.MatchString(asm):
			m := addRSPImmLine.FindStringSubmatch(asm)
			if n, err := strconv.ParseInt(m[1], 0, 64); err == nil {
				if n < 0 {
					depth += int(-n)
				} else {
					depth = max(0, depth-int(n))
				}
			}
		case andRSPImmLine.MatchString(asm):
			m := andRSPImmLine.FindStringSubmatch(asm)
			if n, err := strconv.ParseInt(m[1], 0, 64); err == nil && n < 0 {
				align := int(-n)
				if align > 8 {
					depth += align - 8
				}
			}
		case movRBPToRSPLine.MatchString(asm):
			depth = min(depth, 8)
		case leaveqLine.MatchString(asm):
			depth = 0
		}
		if depth > maxDepth {
			maxDepth = depth
		}
	}
	return maxDepth
}

func init() {
	internal.RegisterTarget("amd64", internal.Target{
		GOARCH:             "amd64",
		BuildTags:          "//go:build !noasm && amd64\n",
		ClangTriple:        "amd64-linux-gnu",
		ClangOptions:       []string{"-mno-red-zone", "-mstackrealign"},
		ParseAssembly:      parseAssembly,
		ParseObjectDump:    parseObjectDump,
		GenerateGoAssembly: generateGoAssembly,
	})
}

func generateLine(line internal.Line) string {
	var builder strings.Builder
	builder.WriteString("\t")
	if strings.HasPrefix(line.Assembly, "j") {
		splits := strings.Split(line.Assembly, ".")
		op := strings.TrimSpace(splits[0])
		operand := splits[1]
		fmt.Fprintf(&builder, "%s %s", strings.ToUpper(op), operand)
	} else if matches := leaqRIPLine.FindStringSubmatch(line.Assembly); matches != nil {
		fmt.Fprintf(&builder, "LEAQ %s<>(SB), %s", dataSymbolName(matches[1]), amd64Register(matches[2]))
	} else if matches := ripRelativeDataLoadLine.FindStringSubmatch(line.Assembly); matches != nil {
		fmt.Fprintf(&builder, "%s %s<>(SB), %s",
			strings.ToUpper(matches[1]), dataSymbolName(matches[2]), amd64Register(matches[3]))
	} else {
		pos := 0
		for pos < len(line.Binary) {
			if pos > 0 {
				builder.WriteString("; ")
			}
			if len(line.Binary)-pos >= 8 {
				fmt.Fprintf(&builder, "QUAD $0x%02x%02x%02x%02x%02x%02x%02x%02x",
					line.Binary[pos+7], line.Binary[pos+6], line.Binary[pos+5], line.Binary[pos+4],
					line.Binary[pos+3], line.Binary[pos+2], line.Binary[pos+1], line.Binary[pos])
				pos += 8
			} else if len(line.Binary)-pos >= 4 {
				fmt.Fprintf(&builder, "LONG $0x%02x%02x%02x%02x",
					line.Binary[pos+3], line.Binary[pos+2], line.Binary[pos+1], line.Binary[pos])
				pos += 4
			} else if len(line.Binary)-pos >= 2 {
				fmt.Fprintf(&builder, "WORD $0x%02x%02x", line.Binary[pos+1], line.Binary[pos])
				pos += 2
			} else {
				fmt.Fprintf(&builder, "BYTE $0x%02x", line.Binary[pos])
				pos += 1
			}
		}
		builder.WriteString("\t// ")
		builder.WriteString(line.Assembly)
	}
	builder.WriteString("\n")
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
		cfi          = internal.NewCFIStackTracker(8)
	)
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, ".section") {
			dataSection = strings.Contains(trimmed, ".rodata") || strings.Contains(trimmed, ".rdata") || strings.Contains(trimmed, ".data") || strings.Contains(trimmed, ".sdata")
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
			if len(lines) > 0 && lines[len(lines)-1].Assembly == "" {
				// If the last line is a label, append the label to the last line.
				lines[len(lines)-1].Labels = append(lines[len(lines)-1].Labels, labelName)
			} else {
				functions[functionName] = append(functions[functionName], internal.Line{Labels: []string{labelName}})
			}
		} else if codeLine.MatchString(line) {
			asm := sanitizeAsm(line)
			if labelName == "" {
				functions[functionName] = append(functions[functionName], internal.Line{Assembly: asm})
			} else {
				lines := functions[functionName]
				if len(lines) == 0 {
					functions[functionName] = append(functions[functionName], internal.Line{Labels: []string{labelName}})
					lines = functions[functionName]
				}
				lines[len(lines)-1].Assembly = asm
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

func sanitizeAsm(asm string) string {
	asm = strings.TrimSpace(asm)
	asm = strings.Split(asm, "//")[0]
	asm = strings.TrimSpace(asm)
	return asm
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
			var (
				binary   strings.Builder
				assembly string
			)
			for i, s := range splits {
				if s == "" || unicode.IsSpace(rune(s[0])) {
					assembly = strings.Join(splits[i:], " ")
					assembly = strings.TrimSpace(assembly)
					break
				}
				decoded, err := hex.DecodeString(s)
				if err != nil {
					return fmt.Errorf("%d: invalid amd64 instruction bytes %q: %w", i, s, err)
				}
				binary.Write(decoded)
			}

			assembly = sanitizeAsm(assembly)
			if strings.Contains(assembly, "nop") {
				continue
			}
			if assembly == "" {
				return fmt.Errorf("try to increase --insn-width of objdump")
			} else if strings.HasPrefix(assembly, "nop") ||
				assembly == "xchg   %ax,%ax" ||
				assembly == "cs nopw 0x0(%rax,%rax,1)" {
				continue
			}
			if lineNumber >= len(functions[functionName]) {
				return fmt.Errorf("%d: unexpected objectdump line: %s", i, line)
			}
			functions[functionName][lineNumber].Binary = binary.String()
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
		var body strings.Builder
		registerIndex, xmmRegisterIndex, offset := 0, 0, 0
		var stack []internal.StackParameter
		for _, param := range function.Parameters {
			sz := 8
			if !param.Pointer {
				sz = internal.SupportedTypes[param.Type]
			}
			if offset%sz != 0 {
				offset += sz - offset%sz
			}
			if !param.Pointer && (param.Type == "double" || param.Type == "float") {
				if xmmRegisterIndex < len(xmmRegisters) {
					if param.Type == "double" {
						fmt.Fprintf(&body, "	MOVSD %s+%d(FP), %s\n", param.Name, offset, xmmRegisters[xmmRegisterIndex])
					} else {
						fmt.Fprintf(&body, "	MOVSS %s+%d(FP), %s\n", param.Name, offset, xmmRegisters[xmmRegisterIndex])
					}
					xmmRegisterIndex++
				} else {
					stack = append(stack, internal.StackParameter{FPOffset: offset, Parameter: param})
				}
			} else {
				if registerIndex < len(registers) {
					if !param.Pointer && param.Type == "_Bool" {
						fmt.Fprintf(&body, "	MOVB %s+%d(FP), %s\n", param.Name, offset, registers[registerIndex])
					} else {
						fmt.Fprintf(&body, "	MOVQ %s+%d(FP), %s\n", param.Name, offset, registers[registerIndex])
					}
					registerIndex++
				} else {
					stack = append(stack, internal.StackParameter{FPOffset: offset, Parameter: param})
				}
			}
			offset += sz
		}
		if offset%8 != 0 {
			offset += 8 - offset%8
		}
		wrapperStack := 0
		if len(stack) > 0 {
			wrapperStack = (len(stack) + 1) * 8
		}
		if err := internal.CheckStackSize(function.Name, wrapperStack+function.StackSize, internal.StackNosplitBase-8); err != nil {
			return err
		}
		fmt.Fprintf(&builder, "\nTEXT ·%v(SB), $0-%d\n",
			function.Name, offset+internal.SupportedTypes[function.Type])
		builder.WriteString(body.String())
		if len(stack) > 0 {
			for _, arg := range slices.Backward(stack) {
				fmt.Fprintf(&builder, "\tPUSHQ %s+%d(FP)\n", arg.Name, arg.FPOffset)
			}
			builder.WriteString("\tPUSHQ $0\n")
		}
		for _, line := range function.Lines {
			for _, label := range line.Labels {
				builder.WriteString(label)
				builder.WriteString(":\n")
			}
			if line.Assembly == "retq" {
				if len(stack) > 0 {
					for range len(stack) + 1 {
						builder.WriteString("\tPOPQ DI\n")
					}
				}
				if function.Type != "void" {
					switch function.Type {
					case "int64_t", "long":
						fmt.Fprintf(&builder, "	MOVQ AX, result+%d(FP)\n", offset)
					case "_Bool":
						fmt.Fprintf(&builder, "	MOVB AX, result+%d(FP)\n", offset)
					case "double":
						fmt.Fprintf(&builder, "\tMOVSD X0, result+%d(FP)\n", offset)
					case "float":
						fmt.Fprintf(&builder, "\tMOVSS X0, result+%d(FP)\n", offset)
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
