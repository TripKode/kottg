package compiler

import (
	"strings"
	"testing"
)

func TestBytecodeGeneratorRejectsMultipleContractsPerOutput(t *testing.T) {
	parser := NewParser(NewLexer(`contract First {} contract Second {}`))
	program := parser.ParseProgram()
	if diagnostics := parser.Diagnostics(); len(diagnostics) != 0 {
		t.Fatalf("parse failed: %#v", diagnostics)
	}
	if _, err := NewBytecodeGenerator().Generate(program); err == nil || !strings.Contains(err.Error(), "one contract per bytecode output") {
		t.Fatalf("multiple contracts were not rejected explicitly: %v", err)
	}
}
