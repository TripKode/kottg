package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"

	"github.com/kodechain/kottg/compiler"
)

type checkResult struct {
	SchemaVersion    int                     `json:"schemaVersion"`
	OK               bool                    `json:"ok"`
	BytecodeSize     *int                    `json:"bytecodeSize"`
	GasEstimate      *compiler.GasEstimate   `json:"gasEstimate"`
	Diagnostics      []compiler.Diagnostic   `json:"diagnostics"`
	Effects          []compiler.EffectReport `json:"effects"`
	RemovedFunctions []removedFunctionReport `json:"removedFunctions"`
	Baseline         string                  `json:"baseline,omitempty"`
}

type removedFunctionReport struct {
	Contract              string            `json:"contract"`
	Function              string            `json:"function"`
	FunctionHash          string            `json:"functionHash,omitempty"`
	FunctionHashAlgorithm string            `json:"functionHashAlgorithm,omitempty"`
	FunctionHashKind      string            `json:"functionHashKind,omitempty"`
	BytecodeSize          *int              `json:"bytecodeSize"`
	Effects               []compiler.Effect `json:"effects"`
}

func runCheck(args []string) int {
	flags := flag.NewFlagSet("check", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	input := flags.String("input", "", "Kottg source file (.kg)")
	jsonOutput := flags.Bool("json", false, "write diagnostics as JSON")
	effectsPolicyPath := flags.String("effects-policy", "", "JSON file defining allowed effects per declaration")
	baselinePath := flags.String("baseline", "", "previous successful check JSON for per-function deltas")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *input == "" && flags.NArg() > 0 {
		*input = flags.Arg(0)
	}

	result := checkResult{
		SchemaVersion: 2, OK: true,
		GasEstimate: &compiler.GasEstimate{Status: "unknown", Reason: "no validated static gas model for state-dependent VM execution"},
		Diagnostics: []compiler.Diagnostic{}, Effects: []compiler.EffectReport{},
		RemovedFunctions: []removedFunctionReport{},
	}
	if *input == "" {
		result.OK = false
		result.Diagnostics = append(result.Diagnostics, compiler.Diagnostic{
			Code: "cli.input-required", Severity: "error", Message: "provide a .kg source file",
		})
		return writeCheckResult(result, *jsonOutput)
	}

	source, err := os.ReadFile(*input)
	if err != nil {
		result.OK = false
		result.Diagnostics = append(result.Diagnostics, compiler.Diagnostic{
			Code: "cli.input-unreadable", Severity: "error", Message: err.Error(), File: *input,
		})
		return writeCheckResult(result, *jsonOutput)
	}

	parser := compiler.NewParser(compiler.NewLexer(string(source)))
	program := parser.ParseProgram()
	analysisAvailable := false
	if parserDiagnostics := parser.Diagnostics(); len(parserDiagnostics) > 0 {
		result.OK = false
		for i := range parserDiagnostics {
			parserDiagnostics[i].File = *input
		}
		result.Diagnostics = append(result.Diagnostics, parserDiagnostics...)
	} else {
		analysisAvailable = true
		analyzer := compiler.NewSemanticAnalyzer()
		if !analyzer.Analyze(program) {
			result.OK = false
		}
		result.Effects = analyzer.Effects()
		attachFunctionHashes(program, *input, &result)
		diagnostics := analyzer.Diagnostics()
		for i := range diagnostics {
			diagnostics[i].File = *input
		}
		result.Diagnostics = append(result.Diagnostics, diagnostics...)
		if len(analyzer.Errors()) == 0 {
			compileCheckContracts(program, *input, &result)
		} else {
			markEffectsUncompiled(result.Effects, "not generated because semantic analysis failed")
		}
	}

	if *effectsPolicyPath != "" && analysisAvailable {
		policy, err := readEffectsPolicy(*effectsPolicyPath)
		if err != nil {
			result.OK = false
			result.Diagnostics = append(result.Diagnostics, compiler.Diagnostic{
				Code: "policy.invalid-file", Severity: "error", Message: err.Error(), File: *effectsPolicyPath,
			})
		} else {
			policyDiagnostics := compiler.CheckEffectPolicy(result.Effects, policy)
			for i := range policyDiagnostics {
				if policyDiagnostics[i].Span != nil {
					policyDiagnostics[i].File = *input
				} else {
					policyDiagnostics[i].File = *effectsPolicyPath
				}
			}
			if len(policyDiagnostics) > 0 {
				result.OK = false
				result.Diagnostics = append(result.Diagnostics, policyDiagnostics...)
			}
		}
	}
	if *baselinePath != "" && result.BytecodeSize != nil {
		baseline, err := readCheckBaseline(*baselinePath)
		if err != nil {
			result.OK = false
			result.Diagnostics = append(result.Diagnostics, compiler.Diagnostic{
				Code: "baseline.invalid-file", Severity: "error", Message: err.Error(), File: *baselinePath,
			})
		} else {
			result.Baseline = *baselinePath
			applyFunctionDeltas(&result, baseline)
		}
	}
	return writeCheckResult(result, *jsonOutput)
}

func compileCheckContracts(program *compiler.Program, sourceFile string, result *checkResult) {
	if len(program.Contracts) == 0 {
		result.OK = false
		result.Diagnostics = append(result.Diagnostics, compiler.Diagnostic{
			Code: "compiler.no-contract", Severity: "error", Message: "source contains no contract declarations", File: sourceFile,
		})
		return
	}
	totalSize := 0
	complete := true
	for _, contract := range program.Contracts {
		contractProgram := &compiler.Program{Contracts: []*compiler.ContractDecl{contract}, Spans: program.Spans}
		generator := compiler.NewBytecodeGenerator()
		bytecode, err := generator.Generate(contractProgram)
		if err != nil {
			complete = false
			result.OK = false
			diagnostic := compiler.Diagnostic{
				Code: "backend.codegen", Severity: "error",
				Message: fmt.Sprintf("contract %s: %v", contract.Name, err), File: sourceFile,
			}
			if span, ok := program.SpanOf(contract); ok {
				spanCopy := span
				diagnostic.Span = &spanCopy
			}
			result.Diagnostics = append(result.Diagnostics, diagnostic)
		}
		totalSize += len(bytecode)
		sizes := generator.FunctionBytecodeSizes()
		for i := range result.Effects {
			report := &result.Effects[i]
			if report.Contract != contract.Name {
				continue
			}
			if err == nil {
				if size, ok := sizes[report.Function]; ok {
					sizeCopy := size
					report.BytecodeSize = &sizeCopy
				}
			}
			reason := "no validated static gas model for state-dependent VM execution"
			if report.BytecodeSize == nil {
				if err != nil {
					reason = "gas unknown because contract bytecode generation failed"
				} else {
					reason = "declaration is not emitted by the bytecode backend"
				}
			}
			report.GasEstimate = &compiler.GasEstimate{Status: "unknown", Reason: reason}
			report.Delta = &compiler.FunctionDelta{
				Status: "not_compared", HashStatus: "not_compared",
				EffectsAdded: []compiler.Effect{}, EffectsRemoved: []compiler.Effect{},
			}
		}
	}
	if complete {
		result.BytecodeSize = &totalSize
	} else {
		result.GasEstimate = &compiler.GasEstimate{Status: "unknown", Reason: "bytecode generation failed for one or more contracts"}
	}
}

func markEffectsUncompiled(reports []compiler.EffectReport, reason string) {
	for i := range reports {
		reports[i].GasEstimate = &compiler.GasEstimate{Status: "unknown", Reason: reason}
		reports[i].Delta = &compiler.FunctionDelta{
			Status: "not_compared", HashStatus: "not_compared",
			EffectsAdded: []compiler.Effect{}, EffectsRemoved: []compiler.Effect{},
		}
	}
}

func attachFunctionHashes(program *compiler.Program, sourceFile string, result *checkResult) {
	nodes := make(map[string][]compiler.Node)
	for _, contract := range program.Contracts {
		for _, fn := range contract.Functions {
			key := contract.Name + "." + fn.Name
			nodes[key] = append(nodes[key], fn)
		}
		for _, modifier := range contract.Modifiers {
			key := contract.Name + ".modifier:" + modifier.Name
			nodes[key] = append(nodes[key], modifier)
		}
		if contract.Init != nil {
			key := contract.Name + ".init"
			nodes[key] = append(nodes[key], contract.Init)
		}
	}

	keys := make([]string, 0, len(nodes))
	for key := range nodes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if len(nodes[key]) != 1 {
			result.OK = false
			result.Diagnostics = append(result.Diagnostics, compiler.Diagnostic{
				Code: "compiler.ambiguous-function-id", Severity: "error",
				Message: "cannot assign a unique function hash to duplicate declaration " + key,
				File:    sourceFile,
			})
			continue
		}
		hash, err := compiler.CanonicalASTHash(nodes[key][0])
		if err != nil {
			result.OK = false
			result.Diagnostics = append(result.Diagnostics, compiler.Diagnostic{
				Code: "compiler.function-hash", Severity: "error",
				Message: err.Error(), File: sourceFile,
			})
			continue
		}
		for i := range result.Effects {
			report := &result.Effects[i]
			if report.Contract+"."+report.Function == key {
				report.FunctionHash = hash
				report.FunctionHashAlgorithm = compiler.FunctionHashAlgorithm
				report.FunctionHashKind = compiler.FunctionHashKind
			}
		}
	}
}

func readCheckBaseline(path string) (checkResult, error) {
	file, err := os.Open(path)
	if err != nil {
		return checkResult{}, fmt.Errorf("could not read check baseline: %w", err)
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	var baseline checkResult
	if err := decoder.Decode(&baseline); err != nil {
		return checkResult{}, fmt.Errorf("invalid check baseline JSON: %w", err)
	}
	if (baseline.SchemaVersion != 1 && baseline.SchemaVersion != 2) || !baseline.OK {
		return checkResult{}, fmt.Errorf("baseline must be a successful schemaVersion 1 or 2 check result")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return checkResult{}, fmt.Errorf("invalid check baseline JSON: multiple top-level values")
		}
		return checkResult{}, fmt.Errorf("invalid check baseline JSON: %w", err)
	}
	return baseline, nil
}

func applyFunctionDeltas(current *checkResult, baseline checkResult) {
	previous := make(map[string]compiler.EffectReport, len(baseline.Effects))
	for _, report := range baseline.Effects {
		previous[report.Contract+"."+report.Function] = report
	}
	seen := make(map[string]bool, len(current.Effects))
	for i := range current.Effects {
		report := &current.Effects[i]
		key := report.Contract + "." + report.Function
		seen[key] = true
		delta := &compiler.FunctionDelta{
			Status: "compared", HashStatus: "unavailable",
			EffectsAdded: []compiler.Effect{}, EffectsRemoved: []compiler.Effect{},
		}
		old, exists := previous[key]
		if !exists {
			delta.Added = true
			if report.FunctionHash != "" {
				delta.HashStatus = "added"
			}
			delta.EffectsAdded = append(delta.EffectsAdded, report.Effects...)
			report.Delta = delta
			continue
		}
		if old.BytecodeSize != nil {
			oldSize := *old.BytecodeSize
			delta.PreviousBytecodeSize = &oldSize
			if report.BytecodeSize != nil {
				sizeChange := *report.BytecodeSize - oldSize
				delta.BytecodeSizeChange = &sizeChange
			}
		}
		if report.FunctionHash != "" && old.FunctionHash != "" {
			if report.FunctionHashAlgorithm == old.FunctionHashAlgorithm && report.FunctionHashKind == old.FunctionHashKind {
				changed := report.FunctionHash != old.FunctionHash
				delta.HashStatus = "compared"
				delta.PreviousFunctionHash = old.FunctionHash
				delta.FunctionHashChanged = &changed
			} else {
				delta.HashStatus = "incompatible"
				delta.PreviousFunctionHash = old.FunctionHash
			}
		}
		oldEffects := make(map[compiler.Effect]bool, len(old.Effects))
		newEffects := make(map[compiler.Effect]bool, len(report.Effects))
		for _, effect := range old.Effects {
			oldEffects[effect] = true
		}
		for _, effect := range report.Effects {
			newEffects[effect] = true
			if !oldEffects[effect] {
				delta.EffectsAdded = append(delta.EffectsAdded, effect)
			}
		}
		for _, effect := range old.Effects {
			if !newEffects[effect] {
				delta.EffectsRemoved = append(delta.EffectsRemoved, effect)
			}
		}
		report.Delta = delta
	}
	for key, report := range previous {
		if !seen[key] {
			current.RemovedFunctions = append(current.RemovedFunctions, removedFunctionReport{
				Contract: report.Contract, Function: report.Function,
				FunctionHash:          report.FunctionHash,
				FunctionHashAlgorithm: report.FunctionHashAlgorithm,
				FunctionHashKind:      report.FunctionHashKind,
				BytecodeSize:          report.BytecodeSize, Effects: append([]compiler.Effect(nil), report.Effects...),
			})
		}
	}
	sort.Slice(current.Effects, func(i, j int) bool {
		if current.Effects[i].Contract == current.Effects[j].Contract {
			return current.Effects[i].Function < current.Effects[j].Function
		}
		return current.Effects[i].Contract < current.Effects[j].Contract
	})
	sort.Slice(current.RemovedFunctions, func(i, j int) bool {
		if current.RemovedFunctions[i].Contract == current.RemovedFunctions[j].Contract {
			return current.RemovedFunctions[i].Function < current.RemovedFunctions[j].Function
		}
		return current.RemovedFunctions[i].Contract < current.RemovedFunctions[j].Contract
	})
}

func readEffectsPolicy(path string) (compiler.EffectsPolicy, error) {
	file, err := os.Open(path)
	if err != nil {
		return compiler.EffectsPolicy{}, fmt.Errorf("could not read effects policy: %w", err)
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	var policy compiler.EffectsPolicy
	if err := decoder.Decode(&policy); err != nil {
		return compiler.EffectsPolicy{}, fmt.Errorf("invalid effects policy JSON: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return compiler.EffectsPolicy{}, fmt.Errorf("invalid effects policy JSON: multiple top-level values")
		}
		return compiler.EffectsPolicy{}, fmt.Errorf("invalid effects policy JSON: %w", err)
	}
	return policy, nil
}

func writeCheckResult(result checkResult, jsonOutput bool) int {
	if jsonOutput {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(result); err != nil {
			fmt.Fprintln(os.Stderr, "could not encode check result:", err)
			return 2
		}
	} else if result.OK {
		fmt.Println("check passed")
	} else {
		for _, diagnostic := range result.Diagnostics {
			if diagnostic.Span != nil {
				fmt.Printf("%s:%d:%d: %s: %s\n", diagnostic.File,
					diagnostic.Span.Start.Line, diagnostic.Span.Start.Column,
					diagnostic.Code, diagnostic.Message)
			} else {
				fmt.Printf("%s: %s\n", diagnostic.Code, diagnostic.Message)
			}
		}
	}
	if result.OK {
		return 0
	}
	return 1
}
