package compiler

// SourcePosition uses one-based line and column numbers.
type SourcePosition struct {
	Line   int `json:"line"`
	Column int `json:"column"`
}

// SourceSpan is the half-open source range occupied by a syntax node.
type SourceSpan struct {
	Start SourcePosition `json:"start"`
	End   SourcePosition `json:"end"`
}

// Diagnostic is a stable, machine-readable compiler message.
type Diagnostic struct {
	Code     string      `json:"code"`
	Severity string      `json:"severity"`
	Message  string      `json:"message"`
	File     string      `json:"file,omitempty"`
	Span     *SourceSpan `json:"span,omitempty"`
}

func spanFromTokens(start, end Token) SourceSpan {
	startPosition := SourcePosition{Line: start.Line, Column: start.Column}
	endPosition := SourcePosition{Line: end.Line, Column: end.Column + len(end.Literal)}
	if end.Line == 0 {
		endPosition = startPosition
	}
	return SourceSpan{Start: startPosition, End: endPosition}
}

func cloneDiagnostics(in []Diagnostic) []Diagnostic {
	out := make([]Diagnostic, len(in))
	for i, diagnostic := range in {
		out[i] = diagnostic
		if diagnostic.Span != nil {
			spanCopy := *diagnostic.Span
			out[i].Span = &spanCopy
		}
	}
	return out
}
