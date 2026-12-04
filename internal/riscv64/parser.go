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
package riscv64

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

	symbolLine    = regexp.MustCompile(`^\w+\s+<\w+>:$`)
	dataLine      = regexp.MustCompile(`^\w+:\s+\w+\s+.+$`)
	auipcLine     = regexp.MustCompile(`^auipc\s+([a-z0-9]+), %pcrel_hi\(([.A-Za-z_][.A-Za-z0-9_$]*)\)$`)
	pcrelLine     = regexp.MustCompile(`^addi\s+([a-z0-9]+), ([a-z0-9]+), %pcrel_lo\(.+\)$`)
	addiSPImmLine = regexp.MustCompile(`^addi\s+sp,\s*sp,\s*(-?(?:0x[0-9a-fA-F]+|[0-9]+))(?:\s+#.*)?$`)
	andiSPImmLine = regexp.MustCompile(`^andi\s+sp,\s*sp,\s*(-?(?:0x[0-9a-fA-F]+|[0-9]+))(?:\s+#.*)?$`)

	registers   = []string{"A0", "A1", "A2", "A3", "A4", "A5", "A6", "A7"}
	fpRegisters = []string{"FA0", "FA1", "FA2", "FA3", "FA4", "FA5", "FA6", "FA7"}
	dataSymbols []internal.DataSymbol
)

func dataSymbolName(name string) string {
	return internal.GoDataSymbolName(name)
}

func riscv64Register(reg string) string {
	switch reg {
	case "zero":
		return "ZERO"
	case "ra":
		return "RA"
	case "sp":
		return "SP"
	case "gp":
		return "GP"
	case "tp":
		return "TP"
	case "t0":
		return "T0"
	case "t1":
		return "T1"
	case "t2":
		return "T2"
	case "s0", "fp":
		return "S0"
	case "s1":
		return "S1"
	case "a0":
		return "A0"
	case "a1":
		return "A1"
	case "a2":
		return "A2"
	case "a3":
		return "A3"
	case "a4":
		return "A4"
	case "a5":
		return "A5"
	case "a6":
		return "A6"
	case "a7":
		return "A7"
	default:
		return strings.ToUpper(reg)
	}
}

func init() {
	var prologue strings.Builder
	prologue.WriteString("#define __riscv_vector 1\n")
	for _, typeStr := range []string{"int64", "uint64", "int32", "uint32", "int16", "uint16", "int8", "uint8", "float64", "float32", "float16"} {
		for i := 1; i <= 8; i *= 2 {
			fmt.Fprintf(&prologue, "typedef char v%sm%d_t;\n", typeStr, i)
		}
	}

	internal.RegisterTarget("riscv64", internal.Target{
		GOARCH:      "riscv64",
		BuildTags:   "//go:build !noasm && riscv64\n",
		ClangTriple: "riscv64-linux-gnu",
		Prologue:    prologue.String(),
		// X27 points to the Go routine structure.
		ClangOptions:       []string{"-ffixed-x27"},
		ParseAssembly:      parseAssembly,
		ParseObjectDump:    parseObjectDump,
		GenerateGoAssembly: generateGoAssembly,
	})
}

func generateLine(line internal.Line) string {
	var builder strings.Builder
	builder.WriteString("\t")
	if strings.HasPrefix(line.Assembly, "b") {
		splits := strings.Split(line.Assembly, ".")
		op := strings.TrimSpace(splits[0])
		operand := splits[1]
		fmt.Fprintf(&builder, "%s %s", strings.ToUpper(op), operand)
	} else if strings.HasPrefix(line.Assembly, "j") {
		splits := strings.Split(line.Assembly, "\t")
		label := splits[1][1:]
		fmt.Fprintf(&builder, "JMP %s\n", label)
	} else if matches := auipcLine.FindStringSubmatch(line.Assembly); matches != nil {
		fmt.Fprintf(&builder, "MOV $%s<>(SB), %s", dataSymbolName(matches[2]), riscv64Register(matches[1]))
	} else if pcrelLine.MatchString(line.Assembly) {
		// The preceding AUIPC is rewritten to load the full Go symbol address.
	} else {
		if len(line.Binary) == 8 {
			fmt.Fprintf(&builder, "WORD $0x%v", line.Binary)
		} else {
			_, _ = fmt.Fprintln(os.Stderr, "compressed instructions are not supported.")
			os.Exit(1)
		}
		builder.WriteString("\t// ")
		builder.WriteString(line.Assembly)
	}
	builder.WriteString("\n")
	return builder.String()
}

func estimateStackUsage(lines []internal.Line) int {
	depth, maxDepth := 0, 0
	for _, line := range lines {
		asm := line.Assembly
		switch {
		case addiSPImmLine.MatchString(asm):
			m := addiSPImmLine.FindStringSubmatch(asm)
			if n, err := strconv.ParseInt(m[1], 0, 64); err == nil {
				if n < 0 {
					depth += int(-n)
				} else {
					depth = max(0, depth-int(n))
				}
			}
		case andiSPImmLine.MatchString(asm):
			m := andiSPImmLine.FindStringSubmatch(asm)
			if n, err := strconv.ParseInt(m[1], 0, 64); err == nil && n < 0 {
				align := int(-n)
				if align > 16 {
					depth += align - 16
				}
			}
		}
		if depth > maxDepth {
			maxDepth = depth
		}
	}
	return maxDepth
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
		var body strings.Builder
		registerCount, fpRegisterCount, offset := 0, 0, 0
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
				if fpRegisterCount < len(fpRegisters) {
					if param.Type == "double" {
						fmt.Fprintf(&body, "	MOVD %s+%d(FP), %s\n", param.Name, offset, fpRegisters[fpRegisterCount])
					} else {
						fmt.Fprintf(&body, "	MOVF %s+%d(FP), %s\n", param.Name, offset, fpRegisters[fpRegisterCount])
					}
					fpRegisterCount++
				} else {
					stack = append(stack, internal.StackParameter{FPOffset: offset, Parameter: param})
				}
			} else {
				if registerCount < len(registers) {
					if !param.Pointer && param.Type == "_Bool" {
						fmt.Fprintf(&body, "	MOVB %s+%d(FP), %s\n", param.Name, offset, registers[registerCount])
					} else {
						fmt.Fprintf(&body, "	MOV %s+%d(FP), %s\n", param.Name, offset, registers[registerCount])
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
		fmt.Fprintf(&builder, "\nTEXT ·%v(SB), $0-%d\n",
			function.Name, offset+internal.SupportedTypes[function.Type])
		builder.WriteString(body.String())
		frameSize := 0
		if len(stack) > 0 {
			for _, arg := range stack {
				if arg.Pointer {
					frameSize += 8
				} else {
					frameSize += internal.SupportedTypes[arg.Type]
				}
			}
		}
		if err := internal.CheckStackSize(function.Name, frameSize+function.StackSize, internal.StackNosplitBase); err != nil {
			return err
		}
		if len(stack) > 0 {
			stackoffset := 0
			for i, arg := range stack {
				if i > 0 {
					fmt.Fprintf(&builder, "\tADDI %d, SP, SP\n", frameSize)
				}
				fmt.Fprintf(&builder, "	MOV %s+%d(FP), T0\n", arg.Name, arg.FPOffset)
				fmt.Fprintf(&builder, "	ADDI -%d, SP, SP\n", frameSize)
				fmt.Fprintf(&builder, "	MOV T0, %d(SP)\n", stackoffset)
				if arg.Pointer {
					stackoffset += 8
				} else {
					stackoffset += internal.SupportedTypes[arg.Type]
				}
			}
		}
		for _, line := range function.Lines {
			for _, label := range line.Labels {
				builder.WriteString(label)
				builder.WriteString(":\n")
			}
			if line.Assembly == "ret" {
				if frameSize > 0 {
					fmt.Fprintf(&builder, "\tADDI %d, SP, SP\n", frameSize)
				}
				if function.Type != "void" {
					switch function.Type {
					case "int64_t", "long":
						fmt.Fprintf(&builder, "\tMOV A0, result+%d(FP)\n", offset)
					case "_Bool":
						fmt.Fprintf(&builder, "\tMOVB A0, result+%d(FP)\n", offset)
					case "double":
						fmt.Fprintf(&builder, "\tMOVD FA0, result+%d(FP)\n", offset)
					case "float":
						fmt.Fprintf(&builder, "\tMOVF FA0, result+%d(FP)\n", offset)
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
