package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kodechain/kottg/compiler"
)

func main() {
	paths, err := filepath.Glob(filepath.Join("contracts", "*.kg"))
	fatalIf(err)
	if len(paths) == 0 {
		fatalIf(fmt.Errorf("no .kg contracts found"))
	}

	policy, err := readPolicy(filepath.Join("examples", "SimpleStorage.effects.json"))
	fatalIf(err)
	for _, path := range paths {
		if err := checkContractFile(path, policy); err != nil {
			fatalIf(err)
		}
		fmt.Println("PASS", path)
	}
}

func checkContractFile(path string, policy compiler.EffectsPolicy) error {
	source, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	parser := compiler.NewParser(compiler.NewLexer(string(source)))
	program := parser.ParseProgram()
	if diagnostics := parser.Diagnostics(); len(diagnostics) > 0 {
		return fmt.Errorf("%s: parse diagnostics: %+v", path, diagnostics)
	}
	analyzer := compiler.NewSemanticAnalyzer()
	if !analyzer.Analyze(program) {
		return fmt.Errorf("%s: semantic errors: %s", path, analyzer.PrettyPrint())
	}
	for _, contract := range program.Contracts {
		for _, fn := range contract.Functions {
			if _, err := compiler.CanonicalASTHash(fn); err != nil {
				return fmt.Errorf("%s: cannot fingerprint %s.%s: %w", path, contract.Name, fn.Name, err)
			}
		}
		for _, modifier := range contract.Modifiers {
			if _, err := compiler.CanonicalASTHash(modifier); err != nil {
				return fmt.Errorf("%s: cannot fingerprint %s.modifier:%s: %w", path, contract.Name, modifier.Name, err)
			}
		}
		if contract.Init != nil {
			if _, err := compiler.CanonicalASTHash(contract.Init); err != nil {
				return fmt.Errorf("%s: cannot fingerprint %s.init: %w", path, contract.Name, err)
			}
		}
		oneContract := &compiler.Program{Contracts: []*compiler.ContractDecl{contract}, Spans: program.Spans}
		if _, err := compiler.NewBytecodeGenerator().Generate(oneContract); err != nil {
			return fmt.Errorf("%s: backend error for %s: %w", path, contract.Name, err)
		}
	}
	if filepath.Clean(path) == filepath.Clean(filepath.Join("contracts", "SimpleStorage.kg")) {
		if diagnostics := compiler.CheckEffectPolicy(analyzer.Effects(), policy); len(diagnostics) > 0 {
			return fmt.Errorf("%s: effects policy diagnostics: %+v", path, diagnostics)
		}
	}
	return nil
}

func readPolicy(path string) (compiler.EffectsPolicy, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return compiler.EffectsPolicy{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var policy compiler.EffectsPolicy
	if err := decoder.Decode(&policy); err != nil {
		return compiler.EffectsPolicy{}, fmt.Errorf("invalid effects policy: %w", err)
	}
	return policy, nil
}

func fatalIf(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "contract gate failed:", err)
		os.Exit(1)
	}
}
