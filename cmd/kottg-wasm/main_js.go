//go:build js && wasm

package main

import (
	"encoding/hex"
	"encoding/json"
	"syscall/js"

	"github.com/kodechain/kottg/compiler"
)

const compilerVersion = "1.0.0"

type compileResult struct {
	OK           bool                    `json:"ok"`
	Compiler     string                  `json:"compiler"`
	Target       string                  `json:"target"`
	BytecodeSize int                     `json:"bytecodeSize"`
	GasEstimate  string                  `json:"gasEstimate"`
	Bytecode     string                  `json:"bytecode"`
	Assembly     string                  `json:"assembly"`
	Effects      []compiler.EffectReport `json:"effects"`
	Diagnostics  []compiler.Diagnostic   `json:"diagnostics"`
}

func main() {
	compile := js.FuncOf(func(_ js.Value, args []js.Value) any {
		source := ""
		if len(args) > 0 {
			source = args[0].String()
		}
		result := compileSource(source)
		data, err := json.Marshal(result)
		if err != nil {
			fallback, _ := json.Marshal(compileResult{
				Compiler: compilerVersion, Target: "KodeChain VM", GasEstimate: "unknown",
				Diagnostics: []compiler.Diagnostic{{Code: "compiler.internal", Severity: "error", Message: err.Error()}},
			})
			return string(fallback)
		}
		return string(data)
	})
	js.Global().Set("kottgCompile", compile)
	js.Global().Set("kottgCompilerReady", true)
	select {}
}

func compileSource(source string) compileResult {
	result := compileResult{
		Compiler: compilerVersion, Target: "KodeChain VM", GasEstimate: "unknown",
		Effects: []compiler.EffectReport{}, Diagnostics: []compiler.Diagnostic{},
	}
	if len(source) > 128*1024 {
		result.Diagnostics = append(result.Diagnostics, compiler.Diagnostic{
			Code: "playground.source-too-large", Severity: "error", Message: "source exceeds the 128 KiB playground limit",
		})
		return result
	}

	parser := compiler.NewParser(compiler.NewLexer(source))
	program := parser.ParseProgram()
	if len(parser.Errors()) > 0 {
		result.Diagnostics = parser.Diagnostics()
		if len(result.Diagnostics) == 0 {
			for _, message := range parser.Errors() {
				result.Diagnostics = append(result.Diagnostics, compiler.Diagnostic{Code: "syntax.error", Severity: "error", Message: message})
			}
		}
		return result
	}
	if len(program.Contracts) == 0 {
		result.Diagnostics = append(result.Diagnostics, compiler.Diagnostic{
			Code: "compiler.no-contract", Severity: "error", Message: "source contains no contract declaration",
		})
		return result
	}

	analyzer := compiler.NewSemanticAnalyzer()
	if !analyzer.Analyze(program) {
		result.Diagnostics = analyzer.Diagnostics()
		if len(result.Diagnostics) == 0 {
			for _, message := range analyzer.Errors() {
				result.Diagnostics = append(result.Diagnostics, compiler.Diagnostic{Code: "semantic.error", Severity: "error", Message: message})
			}
		}
		return result
	}
	result.Effects = analyzer.Effects()

	generator := compiler.NewBytecodeGenerator()
	bytecode, err := generator.Generate(program)
	if err != nil {
		message := err.Error()
		if len(generator.Errors()) > 0 {
			message = generator.Errors()[0]
		}
		result.Diagnostics = append(result.Diagnostics, compiler.Diagnostic{
			Code: "backend.codegen", Severity: "error", Message: message,
		})
		return result
	}

	result.OK = true
	result.BytecodeSize = len(bytecode)
	result.Bytecode = "0x" + hex.EncodeToString(bytecode)
	result.Assembly = generator.Disassemble()
	sizes := generator.FunctionBytecodeSizes()
	for i := range result.Effects {
		if size, ok := sizes[result.Effects[i].Function]; ok {
			sizeCopy := size
			result.Effects[i].BytecodeSize = &sizeCopy
		}
	}
	for _, contract := range program.Contracts {
		for _, function := range contract.Functions {
			hash, err := compiler.CanonicalASTHash(function)
			if err != nil {
				continue
			}
			for i := range result.Effects {
				if result.Effects[i].Contract == contract.Name && result.Effects[i].Function == function.Name {
					result.Effects[i].FunctionHash = hash
					result.Effects[i].FunctionHashAlgorithm = compiler.FunctionHashAlgorithm
					result.Effects[i].FunctionHashKind = compiler.FunctionHashKind
				}
			}
		}
	}
	return result
}
