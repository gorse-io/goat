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

	symbolLine      = regexp.MustCompile(`^\w+\s+<\w+>:$`)
	dataLine        = regexp.MustCompile(`^\w+:\s+\w+\s+.+$`)
	larlLine        = regexp.MustCompile(`^larl\s+%r([0-9]+), ([.A-Za-z_][.A-Za-z0-9_$]*)$`)
	r13Ref          = regexp.MustCompile(`%r13\b`)
	gprRef          = regexp.MustCompile(`%r([0-9]+)\b`)
	stmgLmgLine     = regexp.MustCompile(`^(stmg|lmg)\s+%r([0-9]+),\s*%r([0-9]+),\s*(-?[0-9]+)\(%r([0-9]+)\)$`)
	branchTargetRef = regexp.MustCompile(`^(.+,\s*)(\.[A-Za-z0-9_.$]+)$`)

	// s390x even-odd register pair instructions where naming %r12 implicitly clobbers %r13.
	evenOddPairMnemonics = map[string]bool{
		"mlg": true, "mlgr": true, "dlg": true, "dlgr": true,
		"dsg": true, "dsgr": true, "dl": true, "dlr": true,
		"mr": true, "m": true, "d": true, "dr": true,
		"sldl": true, "srdl": true, "slda": true, "srda": true,
		"cds": true, "cdsg": true, "cdsy": true,
	}

	registers   = []string{"R2", "R3", "R4", "R5", "R6"}
	fpRegisters = []string{"F0", "F2", "F4", "F6"}
	dataSymbols []internal.DataSymbol
)

const (
	// Unused slots inside the 160-byte s390x register save area (0(%r15) holds Go's LR,
	// 48..127(%r15) holds stmg/lmg r6..r15).
	r13SpillSlotOffset = 16
	r13TmpSlotOffset   = 24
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

func stripAsmComment(line string) string {
	cleaned, _, _ := strings.Cut(line, "#")
	cleaned, _, _ = strings.Cut(cleaned, "//")
	return strings.TrimSpace(cleaned)
}

func chooseScratchRegister(inst string) (string, error) {
	used := make(map[int]bool)
	for _, match := range gprRef.FindAllStringSubmatch(inst, -1) {
		if n, err := strconv.Atoi(match[1]); err == nil {
			used[n] = true
		}
	}
	// Avoid %r0 (cannot be used as a base/index register), %r13 (g), %r14 (LR), %r15 (SP).
	for _, cand := range []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12} {
		if !used[cand] {
			return fmt.Sprintf("%%r%d", cand), nil
		}
	}
	return "", fmt.Errorf("no free scratch register available to rewrite s390x %%r13 instruction: %s", inst)
}

func isBranchMnemonic(mnemonic string) bool {
	if strings.HasPrefix(mnemonic, "j") || strings.HasPrefix(mnemonic, "br") {
		return true
	}
	// Compare-and-branch instructions (e.g. cij, cgij, crj, cgrj, clij, clgij, clrj, clgrj).
	return strings.HasPrefix(mnemonic, "c") && strings.HasSuffix(mnemonic, "j")
}

// preprocessAssembly rewrites Clang-generated s390x assembly so Go's g register (%r13)
// is never modified or saved/restored.
func preprocessAssembly(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(string(raw), "\n")
	var out []string
	labelCounter := 0
	inDataSection := false

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, ".section") {
			inDataSection = strings.Contains(trimmed, ".rodata") || strings.Contains(trimmed, ".data") || strings.Contains(trimmed, ".sdata")
		} else if trimmed == ".text" {
			inDataSection = false
		}
		if inDataSection || !codeLine.MatchString(line) || attributeLine.MatchString(line) {
			out = append(out, line)
			continue
		}

		inst := stripAsmComment(line)
		fields := strings.Fields(inst)
		if len(fields) == 0 {
			out = append(out, line)
			continue
		}
		mnemonic := fields[0]

		// Reject even-odd register pair instructions that implicitly clobber %r13 via %r12.
		if evenOddPairMnemonics[mnemonic] && len(fields) >= 2 && strings.TrimSuffix(fields[1], ",") == "%r12" {
			return fmt.Errorf("s390x instruction %q implicitly clobbers %%r13 (Go's g register)", inst)
		}

		// Split stmg/lmg ranges that include %r13 so %r13 is never saved or overwritten.
		if m := stmgLmgLine.FindStringSubmatch(inst); m != nil {
			op := m[1]
			startReg, err1 := strconv.Atoi(m[2])
			endReg, err2 := strconv.Atoi(m[3])
			disp, err3 := strconv.Atoi(m[4])
			baseReg, err4 := strconv.Atoi(m[5])
			if err1 == nil && err2 == nil && err3 == nil && err4 == nil && startReg <= 13 && endReg >= 13 {
				var leftInst, rightInst string
				if startReg <= 12 {
					if startReg == 12 {
						singleOp := "stg"
						if op == "lmg" {
							singleOp = "lg"
						}
						leftInst = fmt.Sprintf("\t%s\t%%r12, %d(%%r%d)", singleOp, disp, baseReg)
					} else {
						leftInst = fmt.Sprintf("\t%s\t%%r%d, %%r12, %d(%%r%d)", op, startReg, disp, baseReg)
					}
				}
				if endReg >= 14 {
					rightDisp := disp + (14-startReg)*8
					if endReg == 14 {
						singleOp := "stg"
						if op == "lmg" {
							singleOp = "lg"
						}
						rightInst = fmt.Sprintf("\t%s\t%%r14, %d(%%r%d)", singleOp, rightDisp, baseReg)
					} else {
						rightInst = fmt.Sprintf("\t%s\t%%r14, %%r%d, %d(%%r%d)", op, endReg, rightDisp, baseReg)
					}
				}
				// For lmg, restore the half containing baseReg last so baseReg remains valid
				// when executing the other half.
				if op == "lmg" && baseReg >= startReg && baseReg <= 12 {
					if rightInst != "" {
						out = append(out, rightInst)
					}
					if leftInst != "" {
						out = append(out, leftInst)
					}
				} else {
					if leftInst != "" {
						out = append(out, leftInst)
					}
					if rightInst != "" {
						out = append(out, rightInst)
					}
				}
				continue
			}
		}

		if !r13Ref.MatchString(inst) {
			out = append(out, line)
			continue
		}

		scratch, err := chooseScratchRegister(inst)
		if err != nil {
			return err
		}
		rewritten := r13Ref.ReplaceAllString(inst, scratch)

		if isBranchMnemonic(mnemonic) {
			bm := branchTargetRef.FindStringSubmatch(rewritten)
			if bm == nil {
				return fmt.Errorf("unsupported s390x branch using %%r13: %s", inst)
			}
			labelCounter++
			takenLabel := fmt.Sprintf(".Lgoat_r13_taken_%d", labelCounter)
			fallLabel := fmt.Sprintf(".Lgoat_r13_fall_%d", labelCounter)
			out = append(out,
				fmt.Sprintf("\tstg\t%s, %d(%%r15)", scratch, r13TmpSlotOffset),
				fmt.Sprintf("\tlg\t%s, %d(%%r15)", scratch, r13SpillSlotOffset),
				fmt.Sprintf("\t%s%s", bm[1], takenLabel),
				fmt.Sprintf("\tstg\t%s, %d(%%r15)", scratch, r13SpillSlotOffset),
				fmt.Sprintf("\tlg\t%s, %d(%%r15)", scratch, r13TmpSlotOffset),
				fmt.Sprintf("\tj\t%s", fallLabel),
				takenLabel+":",
				fmt.Sprintf("\tstg\t%s, %d(%%r15)", scratch, r13SpillSlotOffset),
				fmt.Sprintf("\tlg\t%s, %d(%%r15)", scratch, r13TmpSlotOffset),
				fmt.Sprintf("\tj\t%s", bm[2]),
				fallLabel+":",
			)
			continue
		}

		out = append(out,
			fmt.Sprintf("\tstg\t%s, %d(%%r15)", scratch, r13TmpSlotOffset),
			fmt.Sprintf("\tlg\t%s, %d(%%r15)", scratch, r13SpillSlotOffset),
			"\t"+rewritten,
			fmt.Sprintf("\tstg\t%s, %d(%%r15)", scratch, r13SpillSlotOffset),
			fmt.Sprintf("\tlg\t%s, %d(%%r15)", scratch, r13TmpSlotOffset),
		)
	}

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
			if strings.HasPrefix(line.Assembly, "br") && strings.Contains(line.Assembly, "%r14") {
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
