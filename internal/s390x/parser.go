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
package s390x

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/gorse-io/goat/internal"
	"github.com/klauspost/asmfmt"
)

const callerStackAreaSize = 160

var (
	attributeLine = regexp.MustCompile(`^\s+\..+$`)
	nameLine      = regexp.MustCompile(`^\w+:.*$`)
	dataNameLine  = regexp.MustCompile(`^[.\w$]+:.*$`)
	labelLine     = regexp.MustCompile(`^\.\w+_\d+:.*$`)
	codeLine      = regexp.MustCompile(`^\s+\w+.+$`)

	symbolLine    = regexp.MustCompile(`^\w+\s+<\w+>:$`)
	dataLine      = regexp.MustCompile(`^\w+:\s+\w+\s+.+$`)
	larlLine      = regexp.MustCompile(`^larl\s+%r([0-9]+), ([.A-Za-z_][.A-Za-z0-9_$]*)$`)
	bcrReturnLine = regexp.MustCompile(`^bcr\s+([0-9]+),\s*%r14$`)
	cmpBrRetLine  = regexp.MustCompile(`^(c(?:l)?(?:g)?(?:i|r))b([a-z]+)\s+(.+),\s*0\(%r14\)$`)
	condRetMasks  = map[string]int{
		"br":    15,
		"bor":   1,
		"bhr":   2,
		"bnler": 2,
		"blr":   4,
		"bnher": 4,
		"blhr":  6,
		"bner":  7,
		"ber":   8,
		"bnlhr": 9,
		"bher":  10,
		"bnlr":  11,
		"bler":  12,
		"bnhr":  13,
		"bnor":  14,
	}

	registers   = []string{"R2", "R3", "R4", "R5", "R6"}
	fpRegisters = []string{"F0", "F2", "F4", "F6"}
	dataSymbols []internal.DataSymbol
)

func dataSymbolName(name string) string {
	return internal.GoDataSymbolName(name)
}

func init() {
	internal.RegisterTarget("s390x", internal.Target{
		GOARCH:             "s390x",
		BuildTags:          "//go:build !noasm && s390x\n",
		ClangTriple:        "s390x-linux-gnu",
		PreprocessAssembly: preprocessAssembly,
		ParseAssembly:      parseAssembly,
		ParseObjectDump:    parseObjectDump,
		GenerateGoAssembly: generateGoAssembly,
	})
}

func isReturnInstruction(asm string) bool {
	fields := strings.Fields(asm)
	return len(fields) == 2 && fields[0] == "br" && fields[1] == "%r14"
}

// preprocessAssembly redirects all early/conditional returns in each s390x function
// to a single trailing `br %r14` label before assembling to an object file. Because
// GoAT only expands that single trailing return, all internal PC-relative branches
// retain exact byte displacements.
func preprocessAssembly(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(string(raw), "\n")
	var out []string
	inDataSection := false
	currentFunc := ""
	funcIndex := 0
	retLabel := ""
	needRetLabel := false

	flushFunc := func() {
		if needRetLabel {
			out = append(out, retLabel+":", "\tbr\t%r14")
			needRetLabel = false
		}
		currentFunc = ""
		retLabel = ""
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
				funcIndex++
				retLabel = fmt.Sprintf(".Lgoat_ret_%d", funcIndex)
			}
			out = append(out, line)
			continue
		}
		if currentFunc == "" || inDataSection || !codeLine.MatchString(line) || attributeLine.MatchString(line) {
			out = append(out, line)
			continue
		}

		inst, _, _ := strings.Cut(trimmed, "#")
		inst, _, _ = strings.Cut(inst, "//")
		inst = strings.TrimSpace(inst)

		if m := cmpBrRetLine.FindStringSubmatch(inst); m != nil {
			needRetLabel = true
			out = append(out, fmt.Sprintf("\t%sj%s\t%s, %s", m[1], m[2], m[3], retLabel))
			continue
		}
		if m := bcrReturnLine.FindStringSubmatch(inst); m != nil {
			needRetLabel = true
			out = append(out, fmt.Sprintf("\tbrcl\t%s, %s", m[1], retLabel))
			continue
		}
		fields := strings.Fields(inst)
		if len(fields) == 2 && fields[1] == "%r14" {
			if mask, ok := condRetMasks[fields[0]]; ok {
				needRetLabel = true
				out = append(out, fmt.Sprintf("\tbrcl\t%d, %s", mask, retLabel))
				continue
			}
		}
		out = append(out, line)
	}
	flushFunc()

	return os.WriteFile(path, []byte(strings.Join(out, "\n")), 0o600)
}

func generateLine(line internal.Line) string {
	var builder strings.Builder
	if matches := larlLine.FindStringSubmatch(line.Assembly); matches != nil {
		fmt.Fprintf(&builder, "	MOVD $%s<>(SB), R%s\n", dataSymbolName(matches[2]), matches[1])
		return builder.String()
	}
	builder.WriteString("\t")
	for i := 0; i < len(line.Binary); i++ {
		if i > 0 {
			builder.WriteString("\n\t")
		}
		fmt.Fprintf(&builder, "BYTE $0x%02x", line.Binary[i])
	}
	builder.WriteString("\t// ")
	builder.WriteString(line.Assembly)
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
		switch {
		case func() bool {
			parsed, ok, err := internal.ParseDataDirective(line, binary.BigEndian)
			if err != nil {
				return false
			}
			if ok && dataName != "" {
				if len(data) > 0 && data[len(data)-1].Name == dataName {
					data[len(data)-1].Data = append(data[len(data)-1].Data, parsed...)
				} else {
					data = append(data, internal.DataSymbol{Name: dataName, Data: parsed})
				}
				return true
			}
			return false
		}():
			continue
		case attributeLine.MatchString(line):
			continue
		case nameLine.MatchString(line):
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
		case labelLine.MatchString(line):
			labelName = strings.TrimPrefix(strings.Split(line, ":")[0], ".")
			lines := functions[functionName]
			if len(lines) > 0 && lines[len(lines)-1].Assembly == "" {
				lines[len(lines)-1].Labels = append(lines[len(lines)-1].Labels, labelName)
			} else {
				functions[functionName] = append(functions[functionName], internal.Line{Labels: []string{labelName}})
			}
		case codeLine.MatchString(line):
			asm := sanitizeAsm(line)
			if strings.HasPrefix(asm, "aghi") && strings.Contains(asm, "%r15") {
				fields := strings.FieldsFunc(asm, func(r rune) bool {
					return unicode.IsSpace(r) || r == ','
				})
				if len(fields) >= 3 && strings.HasPrefix(fields[2], "-") {
					if size, convErr := strconv.Atoi(strings.TrimPrefix(fields[2], "-")); convErr == nil {
						stackSizes[functionName] = size
					}
				}
			}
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
		switch {
		case symbolLine.MatchString(line):
			functionName = strings.Split(line, "<")[1]
			functionName = strings.Split(functionName, ">")[0]
			lineNumber = 0
		case dataLine.MatchString(line):
			data := strings.TrimSpace(strings.Split(line, ":")[1])
			splits := strings.Split(data, " ")
			var (
				binary   strings.Builder
				assembly string
			)
			for i, s := range splits {
				if s == "" || unicode.IsSpace(rune(s[0])) {
					assembly = sanitizeAsm(strings.Join(splits[i:], " "))
					break
				}
				decoded, err := hex.DecodeString(s)
				if err != nil {
					return fmt.Errorf("%d: invalid s390x instruction bytes %q: %w", i, s, err)
				}
				binary.Write(decoded)
			}
			if assembly == "" {
				return fmt.Errorf("try to increase --insn-width of objdump")
			}
			if strings.Contains(assembly, "nop") {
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

func parameterSize(param internal.Parameter) int {
	if param.Pointer {
		return 8
	}
	return internal.SupportedTypes[param.Type]
}

func resultSize(typ string) int {
	switch typ {
	case "void":
		return 0
	case "_Bool":
		return 1
	case "float":
		return 4
	case "double", "int64_t", "long":
		return 8
	default:
		_, _ = fmt.Fprintln(os.Stderr, "unsupported return type:", typ)
		os.Exit(1)
		return 0
	}
}

func stackSlotValueOffset(param internal.Parameter) int {
	if param.Pointer {
		return 0
	}
	switch param.Type {
	case "_Bool":
		return 7
	case "float":
		return 4
	default:
		return 0
	}
}

func emitStoreFromFP(builder *strings.Builder, param internal.Parameter, srcOffset, dstOffset int) {
	switch {
	case param.Pointer:
		fmt.Fprintf(builder, "\tMOVD %s+%d(FP), R0\n", param.Name, srcOffset)
		fmt.Fprintf(builder, "\tMOVD R0, %d(R15)\n", dstOffset)
	case param.Type == "_Bool":
		fmt.Fprintf(builder, "\tMOVBZ %s+%d(FP), R0\n", param.Name, srcOffset)
		fmt.Fprintf(builder, "\tMOVBZ R0, %d(R15)\n", dstOffset)
	case param.Type == "float":
		fmt.Fprintf(builder, "\tMOVWZ %s+%d(FP), R0\n", param.Name, srcOffset)
		fmt.Fprintf(builder, "\tMOVWZ R0, %d(R15)\n", dstOffset)
	case param.Type == "double" || param.Type == "int64_t" || param.Type == "long":
		fmt.Fprintf(builder, "\tMOVD %s+%d(FP), R0\n", param.Name, srcOffset)
		fmt.Fprintf(builder, "\tMOVD R0, %d(R15)\n", dstOffset)
	default:
		_, _ = fmt.Fprintln(os.Stderr, "unsupported stack parameter type:", param.Type)
		os.Exit(1)
	}
}

func generateGoAssembly(buildTags string, header string, goAssemblyPath string, functions []internal.Function) error {
	var builder strings.Builder
	builder.WriteString(buildTags)
	builder.WriteString(header)
	builder.WriteString(internal.GenerateDataSymbols(dataSymbols, binary.BigEndian))
	for _, function := range functions {
		var body strings.Builder
		registerCount, fpRegisterCount, offset := 0, 0, 0
		var stack []internal.StackParameter
		for _, param := range function.Parameters {
			sz := parameterSize(param)
			if offset%sz != 0 {
				offset += sz - offset%sz
			}
			if !param.Pointer && (param.Type == "double" || param.Type == "float") {
				if fpRegisterCount < len(fpRegisters) {
					if param.Type == "double" {
						fmt.Fprintf(&body, "\tFMOVD %s+%d(FP), %s\n", param.Name, offset, fpRegisters[fpRegisterCount])
					} else {
						fmt.Fprintf(&body, "\tFMOVS %s+%d(FP), %s\n", param.Name, offset, fpRegisters[fpRegisterCount])
					}
					fpRegisterCount++
				} else {
					stack = append(stack, internal.StackParameter{FPOffset: offset, Parameter: param})
				}
			} else {
				if registerCount < len(registers) {
					switch {
					case param.Pointer, param.Type == "double", param.Type == "int64_t", param.Type == "long":
						fmt.Fprintf(&body, "\tMOVD %s+%d(FP), %s\n", param.Name, offset, registers[registerCount])
					case param.Type == "_Bool":
						fmt.Fprintf(&body, "\tMOVBZ %s+%d(FP), %s\n", param.Name, offset, registers[registerCount])
					case param.Type == "float":
						fmt.Fprintf(&body, "\tMOVWZ %s+%d(FP), %s\n", param.Name, offset, registers[registerCount])
					default:
						return fmt.Errorf("unsupported parameter type: %v", param.Type)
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
		resultOffset := offset
		argSize := resultOffset + resultSize(function.Type)

		frameSize := callerStackAreaSize + len(stack)*8
		fmt.Fprintf(&builder, "\nTEXT ·%v(SB), $%d-%d\n",
			function.Name, frameSize, argSize)
		builder.WriteString(body.String())
		if len(stack) > 0 {
			for i, arg := range stack {
				slotBase := callerStackAreaSize + i*8
				emitStoreFromFP(&builder, arg.Parameter, arg.FPOffset, slotBase+stackSlotValueOffset(arg.Parameter))
			}
		}
		for _, line := range function.Lines {
			for _, label := range line.Labels {
				builder.WriteString(label)
				builder.WriteString(":\n")
			}
			if isReturnInstruction(line.Assembly) {
				if function.Type != "void" {
					switch function.Type {
					case "int64_t", "long":
						fmt.Fprintf(&builder, "\tMOVD R2, result+%d(FP)\n", resultOffset)
					case "_Bool":
						fmt.Fprintf(&builder, "\tMOVBZ R2, result+%d(FP)\n", resultOffset)
					case "double":
						fmt.Fprintf(&builder, "\tFMOVD F0, result+%d(FP)\n", resultOffset)
					case "float":
						fmt.Fprintf(&builder, "\tFMOVS F0, result+%d(FP)\n", resultOffset)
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
