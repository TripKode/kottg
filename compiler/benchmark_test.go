package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func BenchmarkCompileContracts(b *testing.B) {
	paths, err := filepath.Glob(filepath.Join("..", "contracts", "*.kg"))
	if err != nil {
		b.Fatal(err)
	}
	if len(paths) == 0 {
		b.Fatal("no .kg contracts found")
	}
	for _, path := range paths {
		path := path
		b.Run(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), func(b *testing.B) {
			source, err := os.ReadFile(path)
			if err != nil {
				b.Fatal(err)
			}
			sourceText := string(source)
			b.ReportAllocs()
			b.SetBytes(int64(len(source)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := compilePipeline(sourceText); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func compilePipeline(source string) error {
	_, err := compilePipelineBytecode(source)
	return err
}

func compilePipelineBytecode(source string) ([]byte, error) {
	parser := NewParser(NewLexer(source))
	program := parser.ParseProgram()
	if errs := parser.Errors(); len(errs) != 0 {
		return nil, errString(strings.Join(errs, "\n"))
	}
	analyzer := NewSemanticAnalyzer()
	if !analyzer.Analyze(program) {
		return nil, errString(analyzer.PrettyPrint())
	}
	return NewBytecodeGenerator().Generate(program)
}

type errString string

func (err errString) Error() string { return string(err) }
