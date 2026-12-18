package compiler

import (
	"encoding/hex"
	"strings"
	"testing"
)

func parseHashTestFunction(t *testing.T, source string) *Function {
	t.Helper()
	parser := NewParser(NewLexer(source))
	program := parser.ParseProgram()
	if diagnostics := parser.Diagnostics(); len(diagnostics) != 0 {
		t.Fatalf("parse failed: %#v", diagnostics)
	}
	if len(program.Contracts) != 1 || len(program.Contracts[0].Functions) != 1 {
		t.Fatalf("expected one contract function, got %#v", program.Contracts)
	}
	return program.Contracts[0].Functions[0]
}

func TestCanonicalASTHashIgnoresFormattingAndSpans(t *testing.T) {
	compact := parseHashTestFunction(t, `contract Hash { view fn read(x: u256) -> u256 { return x + 1 } }`)
	formatted := parseHashTestFunction(t, `contract Hash {
    // Formatting and comments are excluded from declaration fingerprints.
    view fn read(x: u256) -> u256 {
        return x + 1
    }
}`)
	compactHash, err := CanonicalASTHash(compact)
	if err != nil {
		t.Fatal(err)
	}
	formattedHash, err := CanonicalASTHash(formatted)
	if err != nil {
		t.Fatal(err)
	}
	if compactHash != formattedHash {
		t.Fatalf("formatting or source spans changed canonical hash: %s != %s", compactHash, formattedHash)
	}
	decoded, err := hex.DecodeString(compactHash)
	if err != nil || len(decoded) != 32 {
		t.Fatalf("hash is not a SHA-256 hex digest: %q (%v)", compactHash, err)
	}
}

func TestCanonicalASTHashTracksBehaviorAndSignature(t *testing.T) {
	base := parseHashTestFunction(t, `contract Hash { view fn read(x: u256) -> u256 { return x + 1 } }`)
	changedBody := parseHashTestFunction(t, `contract Hash { view fn read(x: u256) -> u256 { return x + 2 } }`)
	changedView := parseHashTestFunction(t, `contract Hash { pub fn read(x: u256) -> u256 { return x + 1 } }`)
	baseHash, err := CanonicalASTHash(base)
	if err != nil {
		t.Fatal(err)
	}
	for name, fn := range map[string]*Function{"body": changedBody, "visibility": changedView} {
		hash, err := CanonicalASTHash(fn)
		if err != nil {
			t.Fatal(err)
		}
		if hash == baseHash {
			t.Errorf("changing function %s did not change canonical hash", name)
		}
	}
}

func TestCanonicalASTHashRejectsCyclesAndNil(t *testing.T) {
	cyclic := &Function{Name: "cycle", Body: &BlockStmt{}}
	cyclic.Body.Statements = []Statement{cyclic.Body}
	if _, err := CanonicalASTHash(cyclic); err == nil || !strings.Contains(err.Error(), "cyclic AST") {
		t.Fatalf("cyclic AST was not rejected: %v", err)
	}
	if _, err := CanonicalASTHash(nil); err == nil {
		t.Fatal("nil AST node was accepted")
	}
}
