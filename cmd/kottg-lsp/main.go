// Command kottg-lsp is a Language Server Protocol server for the Kottg
// smart contract language. It reuses the Kottg compiler front end (lexer,
// parser and semantic analyzer) to provide editors with real-time
// diagnostics, context-aware completion, hover information and document
// symbols over stdio.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kodechain/kottg/compiler"
)

const (
	serverName    = "kottg-lsp"
	serverVersion = "1.0.0"

	// maxDiagnostics caps the diagnostics pushed per document so a badly
	// broken file cannot flood the editor.
	maxDiagnostics = 50

	// diagnosticsDebounce delays recomputation after each edit so fast
	// typing does not reparse on every keystroke.
	diagnosticsDebounce = 200 * time.Millisecond
)

// ---------------------------------------------------------------------------
// JSON-RPC 2.0 plumbing
// ---------------------------------------------------------------------------

type jsonRPCRequest struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type jsonRPCResponse struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type jsonRPCNotification struct {
	Version string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

const (
	errCodeMethodNotFound = -32601
	errCodeInternal       = -32603
)

// conn serializes writes to the server output stream.
type conn struct {
	w       io.Writer
	writeMu sync.Mutex
}

func (c *conn) send(msg any) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshal message: %w", err)
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := fmt.Fprintf(c.w, "Content-Length: %d\r\n\r\n", len(data)); err != nil {
		return err
	}
	_, err = c.w.Write(data)
	return err
}

// readMessage reads one Content-Length framed JSON-RPC message.
func readMessage(r *bufio.Reader) ([]byte, error) {
	contentLength := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			break
		}
		if name, value, found := strings.Cut(trimmed, ":"); found &&
			strings.EqualFold(strings.TrimSpace(name), "content-length") {
			n, convErr := strconv.Atoi(strings.TrimSpace(value))
			if convErr != nil {
				return nil, fmt.Errorf("invalid Content-Length header %q", value)
			}
			contentLength = n
		}
	}
	if contentLength <= 0 {
		return nil, fmt.Errorf("missing or invalid Content-Length header")
	}
	body := make([]byte, contentLength)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}

// ---------------------------------------------------------------------------
// LSP protocol types
// ---------------------------------------------------------------------------

type position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type rng struct {
	Start position `json:"start"`
	End   position `json:"end"`
}

type diagnostic struct {
	Range    rng    `json:"range"`
	Severity int    `json:"severity"`
	Code     string `json:"code,omitempty"`
	Source   string `json:"source"`
	Message  string `json:"message"`
}

type completionItem struct {
	Label         string `json:"label"`
	Kind          int    `json:"kind"`
	Detail        string `json:"detail,omitempty"`
	Documentation string `json:"documentation,omitempty"`
}

type hoverResult struct {
	Contents hoverContents `json:"contents"`
}

type hoverContents struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

type documentSymbol struct {
	Name           string           `json:"name"`
	Kind           int              `json:"kind"`
	Range          rng              `json:"range"`
	SelectionRange rng              `json:"selectionRange"`
	Detail         string           `json:"detail,omitempty"`
	Children       []documentSymbol `json:"children,omitempty"`
}

// LSP CompletionItemKind values used by this server.
const (
	kindFunction = 3
	kindField    = 5
	kindVariable = 6
	kindClass    = 7
	kindProperty = 10
	kindKeyword  = 14
	kindStruct   = 22
	kindEvent    = 23
	kindMethod   = 2
)

// LSP SymbolKind values used by this server.
const (
	symMethod      = 6
	symField       = 8
	symConstructor = 9
	symFunction    = 12
	symStruct      = 23
	symEvent       = 24
)

type initializeResult struct {
	Capabilities serverCapabilities `json:"capabilities"`
	ServerInfo   serverInfo         `json:"serverInfo"`
}

type serverInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type serverCapabilities struct {
	TextDocumentSync       textDocumentSyncOptions `json:"textDocumentSync"`
	CompletionProvider     completionOptions       `json:"completionProvider"`
	HoverProvider          bool                    `json:"hoverProvider"`
	DocumentSymbolProvider bool                    `json:"documentSymbolProvider"`
}

type textDocumentSyncOptions struct {
	OpenClose bool `json:"openClose"`
	Change    int  `json:"change"` // 1 = full document sync
}

type completionOptions struct {
	TriggerChars    []string `json:"triggerCharacters"`
	ResolveProvider bool     `json:"resolveProvider"`
}

type textDocumentIdentifier struct {
	URI string `json:"uri"`
}

type didOpenParams struct {
	TextDocument struct {
		URI        string `json:"uri"`
		LanguageID string `json:"languageId"`
		Version    int    `json:"version"`
		Text       string `json:"text"`
	} `json:"textDocument"`
}

type didChangeParams struct {
	TextDocument struct {
		URI     string `json:"uri"`
		Version int    `json:"version"`
	} `json:"textDocument"`
	ContentChanges []struct {
		Text string `json:"text"` // full sync: replacement text
	} `json:"contentChanges"`
}

type didCloseParams struct {
	TextDocument textDocumentIdentifier `json:"textDocument"`
}

type textDocumentPositionParams struct {
	TextDocument textDocumentIdentifier `json:"textDocument"`
	Position     position               `json:"position"`
}

type publishDiagnosticsParams struct {
	URI         string       `json:"uri"`
	Version     int          `json:"version,omitempty"`
	Diagnostics []diagnostic `json:"diagnostics"`
}

// ---------------------------------------------------------------------------
// Kottg language knowledge bases
// ---------------------------------------------------------------------------

var keywordDocs = map[string]string{
	"contract":    "Declare a new contract.",
	"state":       "Begin the state variables block.",
	"init":        "Constructor function, executed at deployment.",
	"fn":          "Declare a function.",
	"pub":         "Public visibility modifier.",
	"priv":        "Private visibility modifier (default).",
	"view":        "Read-only function modifier; view functions cannot write state.",
	"require":     "Require modifier declaration or runtime assertion.",
	"event":       "Declare an event.",
	"struct":      "Declare a struct.",
	"enum":        "Declare an enum.",
	"let":         "Declare a local variable.",
	"mut":         "Mark a local variable as mutable.",
	"self":        "The current contract instance.",
	"emit":        "Emit a previously declared event.",
	"if":          "Conditional branch.",
	"else":        "Else branch of a conditional.",
	"while":       "While loop.",
	"loop":        "Loop, optionally over a range: loop i in 0..10.",
	"in":          "Loop range iterator.",
	"match":       "Pattern match.",
	"return":      "Return from a function.",
	"break":       "Break out of a loop.",
	"continue":    "Continue with the next loop iteration.",
	"as":          "Explicit type conversion.",
	"assert":      "Assert a condition, reverting on failure.",
	"revert":      "Revert execution with an error message.",
	"try":         "Try block for fallible operations.",
	"catch":       "Catch block for try.",
	"true":        "Boolean literal true.",
	"false":       "Boolean literal false.",
	"msg":         "Message context: sender, value, data, gas.",
	"block":       "Block context: number, timestamp, validator.",
	"tx":          "Transaction context: origin, gasprice.",
	"precompiled": "Precompiled contract methods: getStake, isValidator, beaconRoot, beaconHeight, distributeFees, getValidatorInfo.",
	"indexed":     "Mark an event field as indexed.",
}

// primitiveTypes are the types the backend currently accepts. Signed integer
// types are intentionally omitted: the compiler rejects them.
var primitiveTypes = []string{
	"bool", "u8", "u16", "u32", "u64", "u128", "u256",
	"address", "hash", "bytes", "string",
}

var containerTypes = []struct {
	name   string
	detail string
}{
	{"vec", "vec[T] dynamic list"},
	{"map", "map[K,V] key-value store"},
	{"array", "array[T, N] fixed-size list"},
}

// contextMembers lists the members of the built-in context objects, with
// their types (mirrors the semantic analyzer).
var contextMembers = map[string]map[string]string{
	"msg":   {"sender": "address", "value": "u256", "data": "bytes", "gas": "u64"},
	"block": {"number": "u64", "timestamp": "u64", "validator": "address"},
	"tx":    {"origin": "address", "gasprice": "u256"},
	"self":  {"address": "address", "balance": "u256"},
}

// precompiledMethods maps precompiled method names to their argument counts.
var precompiledMethods = map[string]int{
	"getStake":         1,
	"isValidator":      1,
	"beaconRoot":       1, // also accepts 0 arguments
	"beaconHeight":     0,
	"distributeFees":   2,
	"getValidatorInfo": 1,
}

var memberContextRe = regexp.MustCompile(`(self|msg|block|tx|precompiled)\.([A-Za-z0-9_]*)$`)

// ---------------------------------------------------------------------------
// Server state
// ---------------------------------------------------------------------------

type document struct {
	uri     string
	version int
	text    string
}

type server struct {
	conn *conn

	mu     sync.Mutex
	docs   map[string]*document
	timers map[string]*time.Timer
}

func newServer(c *conn) *server {
	return &server{
		conn:   c,
		docs:   map[string]*document{},
		timers: map[string]*time.Timer{},
	}
}

func serve(stdin io.Reader, stdout io.Writer) {
	s := newServer(&conn{w: stdout})
	r := bufio.NewReader(stdin)
	for {
		body, err := readMessage(r)
		if err != nil {
			if err != io.EOF {
				logf("read error: %v", err)
			}
			return
		}
		var req jsonRPCRequest
		if err := json.Unmarshal(body, &req); err != nil {
			logf("malformed JSON-RPC message: %v", err)
			continue
		}
		s.handle(&req)
		if req.Method == "exit" {
			return
		}
	}
}

func (s *server) handle(req *jsonRPCRequest) {
	isNotification := len(req.ID) == 0 || string(req.ID) == "null"
	respond := func(result any, rpcErr *rpcError) {
		if isNotification {
			return
		}
		if err := s.conn.send(jsonRPCResponse{Version: "2.0", ID: req.ID, Result: result, Error: rpcErr}); err != nil {
			logf("write response: %v", err)
		}
	}

	switch req.Method {
	case "initialize":
		respond(initializeResult{
			Capabilities: serverCapabilities{
				TextDocumentSync: textDocumentSyncOptions{OpenClose: true, Change: 1},
				CompletionProvider: completionOptions{
					TriggerChars:    []string{"."},
					ResolveProvider: false,
				},
				HoverProvider:          true,
				DocumentSymbolProvider: true,
			},
			ServerInfo: serverInfo{Name: serverName, Version: serverVersion},
		}, nil)
	case "initialized", "exit":
		// Handled by the serve loop or ignored.
	case "shutdown":
		respond(nil, nil)
	case "textDocument/didOpen":
		s.didOpen(req.Params)
	case "textDocument/didChange":
		s.didChange(req.Params)
	case "textDocument/didSave":
		var p didCloseParams
		if json.Unmarshal(req.Params, &p) == nil {
			s.scheduleDiagnostics(p.TextDocument.URI)
		}
	case "textDocument/didClose":
		var p didCloseParams
		if json.Unmarshal(req.Params, &p) == nil {
			s.didClose(p.TextDocument.URI)
		}
	case "textDocument/completion":
		respond(s.completion(req.Params), nil)
	case "textDocument/hover":
		respond(s.hover(req.Params), nil)
	case "textDocument/documentSymbol":
		respond(s.documentSymbol(req.Params), nil)
	default:
		if !isNotification && !strings.HasPrefix(req.Method, "$/") {
			respond(nil, &rpcError{Code: errCodeMethodNotFound, Message: "unsupported method: " + req.Method})
		}
	}
}

// ---------------------------------------------------------------------------
// Document synchronization and diagnostics
// ---------------------------------------------------------------------------

func (s *server) didOpen(params json.RawMessage) {
	var p didOpenParams
	if err := json.Unmarshal(params, &p); err != nil {
		logf("bad didOpen params: %v", err)
		return
	}
	s.mu.Lock()
	s.docs[p.TextDocument.URI] = &document{
		uri:     p.TextDocument.URI,
		version: p.TextDocument.Version,
		text:    p.TextDocument.Text,
	}
	s.mu.Unlock()
	s.scheduleDiagnostics(p.TextDocument.URI)
}

func (s *server) didChange(params json.RawMessage) {
	var p didChangeParams
	if err := json.Unmarshal(params, &p); err != nil {
		logf("bad didChange params: %v", err)
		return
	}
	if len(p.ContentChanges) == 0 {
		return
	}
	s.mu.Lock()
	doc, ok := s.docs[p.TextDocument.URI]
	if ok {
		doc.text = p.ContentChanges[0].Text
		doc.version = p.TextDocument.Version
	}
	s.mu.Unlock()
	if ok {
		s.scheduleDiagnostics(p.TextDocument.URI)
	}
}

func (s *server) didClose(uri string) {
	s.mu.Lock()
	delete(s.docs, uri)
	if t, ok := s.timers[uri]; ok {
		t.Stop()
		delete(s.timers, uri)
	}
	s.mu.Unlock()
	_ = s.conn.send(jsonRPCNotification{
		Version: "2.0",
		Method:  "textDocument/publishDiagnostics",
		Params:  publishDiagnosticsParams{URI: uri, Diagnostics: []diagnostic{}},
	})
}

func (s *server) scheduleDiagnostics(uri string) {
	s.mu.Lock()
	if t, ok := s.timers[uri]; ok {
		t.Stop()
	}
	s.timers[uri] = time.AfterFunc(diagnosticsDebounce, func() {
		s.computeAndPublish(uri)
	})
	s.mu.Unlock()
}

func (s *server) computeAndPublish(uri string) {
	s.mu.Lock()
	doc := s.docs[uri]
	s.mu.Unlock()
	if doc == nil {
		return
	}
	diags := convertDiagnostics(analyze(doc.text))
	_ = s.conn.send(jsonRPCNotification{
		Version: "2.0",
		Method:  "textDocument/publishDiagnostics",
		Params:  publishDiagnosticsParams{URI: uri, Version: doc.version, Diagnostics: diags},
	})
}

// analyze runs the compiler front end and returns its diagnostics. Parse
// errors take precedence over semantic errors, mirroring `kottg check`.
func analyze(text string) (diags []compiler.Diagnostic) {
	defer func() {
		if r := recover(); r != nil {
			diags = append(diags, compiler.Diagnostic{
				Code: "internal.error", Severity: "error",
				Message: fmt.Sprintf("analyzer crashed: %v", r),
			})
		}
	}()
	parser := compiler.NewParser(compiler.NewLexer(text))
	program := parser.ParseProgram()
	if parseDiags := parser.Diagnostics(); len(parseDiags) > 0 {
		return capDiagnostics(parseDiags)
	}
	analyzer := compiler.NewSemanticAnalyzer()
	analyzer.Analyze(program)
	return capDiagnostics(analyzer.Diagnostics())
}

func capDiagnostics(in []compiler.Diagnostic) []compiler.Diagnostic {
	if len(in) > maxDiagnostics {
		return in[:maxDiagnostics]
	}
	return in
}

func severityFrom(sev string) int {
	switch sev {
	case "warning":
		return 2
	case "info":
		return 3
	case "hint":
		return 4
	default:
		return 1
	}
}

func convertDiagnostics(in []compiler.Diagnostic) []diagnostic {
	out := make([]diagnostic, 0, len(in))
	for _, d := range in {
		r := rng{
			Start: position{Line: 0, Character: 0},
			End:   position{Line: 0, Character: 1},
		}
		if d.Span != nil {
			startLine := max0(d.Span.Start.Line - 1)
			startChar := max0(d.Span.Start.Column - 1)
			endLine, endChar := startLine, startChar+1
			if d.Span.End.Line > 0 {
				endLine = max0(d.Span.End.Line - 1)
				endChar = max0(d.Span.End.Column - 1)
				if endLine < startLine || (endLine == startLine && endChar <= startChar) {
					endLine, endChar = startLine, startChar+1
				}
			}
			r = rng{
				Start: position{Line: startLine, Character: startChar},
				End:   position{Line: endLine, Character: endChar},
			}
		}
		out = append(out, diagnostic{
			Range:    r,
			Severity: severityFrom(d.Severity),
			Code:     d.Code,
			Source:   "kottg",
			Message:  d.Message,
		})
	}
	return out
}

func max0(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

// ---------------------------------------------------------------------------
// Shared parsing helpers
// ---------------------------------------------------------------------------

func parseProgram(text string) (program *compiler.Program) {
	defer func() {
		if r := recover(); r != nil {
			program = nil
		}
	}()
	parser := compiler.NewParser(compiler.NewLexer(text))
	return parser.ParseProgram()
}

func splitLines(text string) []string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, "\r")
	}
	return lines
}

func isIdentChar(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// wordAt returns the identifier surrounding the given position.
func wordAt(lines []string, pos position) string {
	if pos.Line < 0 || pos.Line >= len(lines) {
		return ""
	}
	line := lines[pos.Line]
	char := max0(pos.Character)
	if char > len(line) {
		char = len(line)
	}
	start := char
	for start > 0 && isIdentChar(line[start-1]) {
		start--
	}
	end := char
	for end < len(line) && isIdentChar(line[end]) {
		end++
	}
	if start == end {
		return ""
	}
	return line[start:end]
}

// contractAt returns the contract whose source span contains the position.
func contractAt(program *compiler.Program, pos position) *compiler.ContractDecl {
	if program == nil {
		return nil
	}
	oneBased := pos.Line + 1
	for _, c := range program.Contracts {
		span, ok := program.SpanOf(c)
		if !ok || span.Start.Line == 0 {
			continue
		}
		if oneBased >= span.Start.Line && (span.End.Line == 0 || oneBased <= span.End.Line) {
			return c
		}
	}
	if len(program.Contracts) == 1 {
		return program.Contracts[0]
	}
	return nil
}

// ---------------------------------------------------------------------------
// Completion
// ---------------------------------------------------------------------------

func (s *server) completion(params json.RawMessage) []completionItem {
	var p textDocumentPositionParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil
	}
	s.mu.Lock()
	doc := s.docs[p.TextDocument.URI]
	s.mu.Unlock()
	if doc == nil {
		return nil
	}

	lines := splitLines(doc.text)
	var prefix string
	if p.Position.Line >= 0 && p.Position.Line < len(lines) {
		char := max0(p.Position.Character)
		if char > len(lines[p.Position.Line]) {
			char = len(lines[p.Position.Line])
		}
		prefix = lines[p.Position.Line][:char]
	}

	program := parseProgram(doc.text)

	if m := memberContextRe.FindStringSubmatch(prefix); m != nil {
		return memberCompletions(m[1], m[2], program, p.Position)
	}
	return generalCompletions(program)
}

func memberCompletions(receiver, _ string, program *compiler.Program, pos position) []completionItem {
	items := make([]completionItem, 0, 16)
	switch receiver {
	case "self":
		if contract := contractAt(program, pos); contract != nil && contract.State != nil {
			for _, v := range contract.State.Variables {
				items = append(items, completionItem{
					Label:  v.Name,
					Kind:   kindField,
					Detail: "state: " + v.Type.TypeName(),
				})
			}
		}
		for name, typeName := range contextMembers["self"] {
			items = append(items, completionItem{
				Label: name, Kind: kindProperty, Detail: "self builtin: " + typeName,
			})
		}
	case "msg", "block", "tx":
		for name, typeName := range contextMembers[receiver] {
			items = append(items, completionItem{
				Label: name, Kind: kindProperty, Detail: receiver + " context: " + typeName,
			})
		}
	case "precompiled":
		for name, args := range precompiledMethods {
			argText := "0 arguments"
			if args == 1 {
				argText = "1 argument"
			} else if args > 1 {
				argText = fmt.Sprintf("%d arguments", args)
			}
			items = append(items, completionItem{
				Label: name, Kind: kindMethod, Detail: "precompiled method, expects " + argText,
			})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Label < items[j].Label })
	return items
}

func generalCompletions(program *compiler.Program) []completionItem {
	seen := map[string]bool{}
	items := make([]completionItem, 0, 64)
	add := func(label string, kind int, detail, doc string) {
		if seen[label] {
			return
		}
		seen[label] = true
		items = append(items, completionItem{Label: label, Kind: kind, Detail: detail, Documentation: doc})
	}

	for kw, doc := range keywordDocs {
		add(kw, kindKeyword, "keyword", doc)
	}
	for _, t := range primitiveTypes {
		add(t, kindClass, "type", "Primitive type.")
	}
	for _, ct := range containerTypes {
		add(ct.name, kindClass, ct.detail, "Container type.")
	}
	if program != nil {
		for _, st := range program.Structs {
			add(st.Name, kindStruct, "struct", "")
		}
		for _, c := range program.Contracts {
			add(c.Name, kindClass, "contract", "")
			for _, fn := range c.Functions {
				add(fn.Name, kindFunction, "fn in "+c.Name, functionSignature(fn))
			}
			for _, m := range c.Modifiers {
				add(m.Name, kindMethod, "modifier in "+c.Name, "require fn "+m.Name+"()")
			}
			for _, e := range c.Events {
				add(e.Name, kindEvent, "event in "+c.Name, "")
			}
			if c.State != nil {
				for _, v := range c.State.Variables {
					add(v.Name, kindField, "state in "+c.Name, v.Type.TypeName())
				}
			}
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Label < items[j].Label })
	return items
}

// ---------------------------------------------------------------------------
// Hover
// ---------------------------------------------------------------------------

func (s *server) hover(params json.RawMessage) *hoverResult {
	var p textDocumentPositionParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil
	}
	s.mu.Lock()
	doc := s.docs[p.TextDocument.URI]
	s.mu.Unlock()
	if doc == nil {
		return nil
	}
	lines := splitLines(doc.text)
	word := wordAt(lines, p.Position)
	if word == "" {
		return nil
	}

	program := parseProgram(doc.text)

	// Context member hover: msg.sender, block.number, ...
	if p.Position.Line >= 0 && p.Position.Line < len(lines) {
		line := lines[p.Position.Line]
		char := max0(p.Position.Character)
		if char > len(line) {
			char = len(line)
		}
		if m := memberContextRe.FindStringSubmatch(line[:char]); m != nil && m[1] != "self" {
			if typeName, ok := contextMembers[m[1]][word]; ok {
				return markdownHover(fmt.Sprintf("`%s.%s: %s`", m[1], word, typeName),
					fmt.Sprintf("Member of the `%s` context object.", m[1]))
			}
		}
		if m := memberContextRe.FindStringSubmatch(line[:char]); m != nil && m[1] == "self" {
			if args, ok := precompiledMethods[word]; ok {
				return markdownHover(fmt.Sprintf("`precompiled.%s(...)`", word),
					fmt.Sprintf("Precompiled method, expects %d argument(s).", args))
			}
		}
	}

	if doc, ok := keywordDocs[word]; ok {
		return markdownHover("`"+word+"`", doc)
	}
	for _, t := range primitiveTypes {
		if t == word {
			return markdownHover("`"+t+"`", "Kottg primitive type.")
		}
	}
	for _, ct := range containerTypes {
		if ct.name == word {
			return markdownHover("`"+ct.name+"[...]`", ct.detail)
		}
	}

	if program == nil {
		return nil
	}
	for _, st := range program.Structs {
		if st.Name == word {
			fieldLines := make([]string, 0, len(st.Fields))
			for _, f := range st.Fields {
				fieldLines = append(fieldLines, fmt.Sprintf("    %s: %s", f.Name, f.Type.TypeName()))
			}
			return markdownHover("```kottg\nstruct "+st.Name+" {\n"+strings.Join(fieldLines, ",\n")+"\n}\n```",
				"Struct declaration.")
		}
	}
	for _, c := range program.Contracts {
		if c.Name == word {
			detail := fmt.Sprintf("Contract with %d function(s), %d state variable(s), %d event(s).",
				len(c.Functions), stateVarCount(c), len(c.Events))
			return markdownHover("```kottg\ncontract "+c.Name+" { ... }\n```", detail)
		}
		for _, fn := range c.Functions {
			if fn.Name == word {
				return markdownHover("```kottg\n"+functionSignature(fn)+"\n```",
					fmt.Sprintf("%s function of contract `%s`.", visibilityLabel(fn), c.Name))
			}
		}
		if c.Init != nil {
			params := make([]string, 0, len(c.Init.Parameters))
			for _, prm := range c.Init.Parameters {
				params = append(params, prm.Name+": "+prm.Type.TypeName())
			}
			if word == "init" {
				return markdownHover("```kottg\ninit("+strings.Join(params, ", ")+")\n```",
					"Constructor of contract `"+c.Name+"`, executed at deployment.")
			}
		}
		for _, m := range c.Modifiers {
			if m.Name == word {
				return markdownHover("```kottg\nrequire fn "+m.Name+"()\n```",
					"Require modifier of contract `"+c.Name+"`.")
			}
		}
		for _, e := range c.Events {
			if e.Name == word {
				fieldLines := make([]string, 0, len(e.Fields))
				for _, f := range e.Fields {
					indexed := ""
					if f.Indexed {
						indexed = " indexed"
					}
					fieldLines = append(fieldLines, fmt.Sprintf("    %s: %s%s", f.Name, f.Type.TypeName(), indexed))
				}
				return markdownHover("```kottg\nevent "+e.Name+" {\n"+strings.Join(fieldLines, ",\n")+"\n}\n```",
					"Event declaration in contract `"+c.Name+"`.")
			}
		}
		if c.State != nil {
			for _, v := range c.State.Variables {
				if v.Name == word {
					return markdownHover(fmt.Sprintf("`%s: %s`", v.Name, v.Type.TypeName()),
						fmt.Sprintf("State variable of contract `%s`.", c.Name))
				}
			}
		}
	}
	if args, ok := precompiledMethods[word]; ok {
		return markdownHover(fmt.Sprintf("`precompiled.%s(...)`", word),
			fmt.Sprintf("Precompiled method, expects %d argument(s).", args))
	}
	return nil
}

func stateVarCount(c *compiler.ContractDecl) int {
	if c.State == nil {
		return 0
	}
	return len(c.State.Variables)
}

func visibilityLabel(fn *compiler.Function) string {
	if fn.Visibility == "" {
		return "Private"
	}
	if fn.Visibility == "pub" {
		return "Public"
	}
	return fn.Visibility
}

func functionSignature(fn *compiler.Function) string {
	var sb strings.Builder
	if fn.Visibility != "" {
		sb.WriteString(fn.Visibility)
		sb.WriteString(" ")
	}
	if fn.IsView {
		sb.WriteString("view ")
	}
	sb.WriteString("fn ")
	sb.WriteString(fn.Name)
	sb.WriteString("(")
	params := make([]string, 0, len(fn.Parameters))
	for _, prm := range fn.Parameters {
		params = append(params, prm.Name+": "+prm.Type.TypeName())
	}
	sb.WriteString(strings.Join(params, ", "))
	sb.WriteString(")")
	if fn.ReturnType != nil {
		sb.WriteString(" -> ")
		sb.WriteString(fn.ReturnType.TypeName())
	}
	if len(fn.Modifiers) > 0 {
		sb.WriteString(" ")
		sb.WriteString(strings.Join(fn.Modifiers, ", "))
	}
	return sb.String()
}

func markdownHover(code, description string) *hoverResult {
	value := code
	if description != "" {
		value += "\n\n" + description
	}
	return &hoverResult{Contents: hoverContents{Kind: "markdown", Value: value}}
}

// ---------------------------------------------------------------------------
// Document symbols
// ---------------------------------------------------------------------------

func (s *server) documentSymbol(params json.RawMessage) []documentSymbol {
	var p struct {
		TextDocument textDocumentIdentifier `json:"textDocument"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil
	}
	s.mu.Lock()
	doc := s.docs[p.TextDocument.URI]
	s.mu.Unlock()
	if doc == nil {
		return nil
	}
	program := parseProgram(doc.text)
	if program == nil {
		return nil
	}
	lines := splitLines(doc.text)
	fallback := rng{Start: position{0, 0}, End: position{len(lines) - 1, len(lines[len(lines)-1])}}

	symbols := make([]documentSymbol, 0, len(program.Contracts)+len(program.Structs))
	for _, st := range program.Structs {
		r := spanToRange(program, st, fallback)
		symbols = append(symbols, documentSymbol{
			Name: st.Name, Kind: symStruct, Range: r, SelectionRange: r, Detail: "struct",
		})
	}
	for _, c := range program.Contracts {
		contractRange := spanToRange(program, c, fallback)
		children := make([]documentSymbol, 0, len(c.Functions)+stateVarCount(c)+len(c.Events))
		if c.State != nil {
			for _, v := range c.State.Variables {
				r := spanToRange(program, v, contractRange)
				children = append(children, documentSymbol{
					Name: v.Name, Kind: symField, Range: r, SelectionRange: r,
					Detail: "state: " + v.Type.TypeName(),
				})
			}
		}
		if c.Init != nil {
			r := spanToRange(program, c.Init, contractRange)
			children = append(children, documentSymbol{
				Name: "init", Kind: symConstructor, Range: r, SelectionRange: r,
			})
		}
		for _, m := range c.Modifiers {
			r := spanToRange(program, m, contractRange)
			children = append(children, documentSymbol{
				Name: m.Name, Kind: symMethod, Range: r, SelectionRange: r, Detail: "modifier",
			})
		}
		for _, fn := range c.Functions {
			r := spanToRange(program, fn, contractRange)
			kind := symFunction
			if fn.Visibility == "pub" {
				kind = symMethod
			}
			children = append(children, documentSymbol{
				Name: fn.Name, Kind: kind, Range: r, SelectionRange: r,
				Detail: functionSignature(fn),
			})
		}
		for _, e := range c.Events {
			r := spanToRange(program, e, contractRange)
			children = append(children, documentSymbol{
				Name: e.Name, Kind: symEvent, Range: r, SelectionRange: r, Detail: "event",
			})
		}
		symbols = append(symbols, documentSymbol{
			Name: c.Name, Kind: 5, Range: contractRange, SelectionRange: contractRange,
			Detail: "contract", Children: children,
		})
	}
	return symbols
}

func spanToRange(program *compiler.Program, node compiler.Node, fallback rng) rng {
	if span, ok := program.SpanOf(node); ok && span.Start.Line > 0 {
		start := position{Line: span.Start.Line - 1, Character: max0(span.Start.Column - 1)}
		end := start
		if span.End.Line > 0 {
			end = position{Line: max0(span.End.Line - 1), Character: max0(span.End.Column - 1)}
		}
		if end.Line < start.Line || (end.Line == start.Line && end.Character <= start.Character) {
			end = position{Line: start.Line, Character: start.Character + 1}
		}
		return rng{Start: start, End: end}
	}
	return fallback
}

// ---------------------------------------------------------------------------
// Entry point
// ---------------------------------------------------------------------------

func logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "kottg-lsp: "+format+"\n", args...)
}

func main() {
	serve(os.Stdin, os.Stdout)
}