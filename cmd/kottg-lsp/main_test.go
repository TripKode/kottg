package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
)

const validContract = `contract Counter {
    state:
        value: u8

    init(start: u8) {
        self.value = start
    }

    pub fn increment() {
        self.value += 1
    }

    view fn get() -> u8 {
        return self.value
    }
}
`

const brokenContract = `contract Broken {
    pub fn oops( {
    }
}
`

type testHarness struct {
	t     *testing.T
	write func(msg any)
	read  func() map[string]any
}

func startTestServer(t *testing.T) *testHarness {
	t.Helper()
	clientToServer, sw := io.Pipe()
	serverToClient, cr := io.Pipe()
	// The server reads requests from clientToServer and writes responses to
	// the second pipe's writer (cr); the test reads them from serverToClient.
	go serve(clientToServer, cr)
	reader := bufio.NewReader(serverToClient)

	h := &testHarness{
		t: t,
		write: func(msg any) {
			data, err := json.Marshal(msg)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if _, err := fmt.Fprintf(sw, "Content-Length: %d\r\n\r\n", len(data)); err != nil {
				t.Fatalf("write header: %v", err)
			}
			if _, err := sw.Write(data); err != nil {
				t.Fatalf("write body: %v", err)
			}
		},
		read: func() map[string]any {
			body, err := readMessage(reader)
			if err != nil {
				t.Fatalf("read message: %v", err)
			}
			var m map[string]any
			if err := json.Unmarshal(body, &m); err != nil {
				t.Fatalf("unmarshal message: %v", err)
			}
			return m
		},
	}
	t.Cleanup(func() {
		sw.Close()
		cr.Close()
	})
	return h
}

func (h *testHarness) request(id int, method string, params any) {
	h.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
}

func (h *testHarness) notify(method string, params any) {
	h.write(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// waitForID reads messages until one with the given id arrives.
func (h *testHarness) waitForID(id int) map[string]any {
	h.t.Helper()
	for {
		m := h.read()
		if v, ok := m["id"].(float64); ok && int(v) == id {
			return m
		}
	}
}

// waitForDiagnostics reads messages until a publishDiagnostics notification
// arrives and returns its diagnostics list.
func (h *testHarness) waitForDiagnostics() []any {
	h.t.Helper()
	for {
		m := h.read()
		if m["method"] == "textDocument/publishDiagnostics" {
			params, ok := m["params"].(map[string]any)
			if !ok {
				h.t.Fatalf("publishDiagnostics without params: %v", m)
			}
			diags, _ := params["diagnostics"].([]any)
			return diags
		}
	}
}

func openDoc(uri, text string) map[string]any {
	return map[string]any{
		"textDocument": map[string]any{
			"uri":        uri,
			"languageId": "kottg",
			"version":    1,
			"text":       text,
		},
	}
}

func TestInitialize(t *testing.T) {
	h := startTestServer(t)
	h.request(1, "initialize", map[string]any{})
	resp := h.waitForID(1)
	result, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("initialize result missing: %v", resp)
	}
	caps, ok := result["capabilities"].(map[string]any)
	if !ok {
		t.Fatalf("capabilities missing: %v", result)
	}
	if _, ok := caps["completionProvider"]; !ok {
		t.Errorf("completionProvider missing from capabilities")
	}
	if caps["hoverProvider"] != true {
		t.Errorf("hoverProvider should be true")
	}
	sync, ok := caps["textDocumentSync"].(map[string]any)
	if !ok || sync["change"].(float64) != 1 {
		t.Errorf("expected full textDocumentSync, got %v", caps["textDocumentSync"])
	}
	h.notify("exit", nil)
}

func TestDiagnosticsOnBrokenContract(t *testing.T) {
	h := startTestServer(t)
	h.request(1, "initialize", map[string]any{})
	h.waitForID(1)
	h.notify("textDocument/didOpen", openDoc("file:///broken.kg", brokenContract))

	diags := h.waitForDiagnostics()
	if len(diags) == 0 {
		t.Fatalf("expected diagnostics for broken contract, got none")
	}
	first, ok := diags[0].(map[string]any)
	if !ok {
		t.Fatalf("diagnostic malformed: %v", diags[0])
	}
	if first["source"] != "kottg" {
		t.Errorf("expected source kottg, got %v", first["source"])
	}
	if first["severity"].(float64) != 1 {
		t.Errorf("expected severity 1 (error), got %v", first["severity"])
	}
	rng, ok := first["range"].(map[string]any)
	if !ok {
		t.Fatalf("diagnostic range malformed: %v", first)
	}
	start := rng["start"].(map[string]any)
	// The parse error is on line 3 (1-based) => line 2 (0-based).
	if start["line"].(float64) != 2 {
		t.Errorf("expected error on 0-based line 2, got %v", start["line"])
	}
	h.notify("exit", nil)
}

func TestNoDiagnosticsOnValidContract(t *testing.T) {
	h := startTestServer(t)
	h.request(1, "initialize", map[string]any{})
	h.waitForID(1)
	h.notify("textDocument/didOpen", openDoc("file:///counter.kg", validContract))

	diags := h.waitForDiagnostics()
	if len(diags) != 0 {
		t.Fatalf("expected no diagnostics for valid contract, got %v", diags)
	}
	h.notify("exit", nil)
}

func TestDiagnosticsUpdateOnChange(t *testing.T) {
	h := startTestServer(t)
	h.request(1, "initialize", map[string]any{})
	h.waitForID(1)
	h.notify("textDocument/didOpen", openDoc("file:///counter.kg", validContract))
	if diags := h.waitForDiagnostics(); len(diags) != 0 {
		t.Fatalf("expected clean open, got %v", diags)
	}

	h.notify("textDocument/didChange", map[string]any{
		"textDocument": map[string]any{"uri": "file:///counter.kg", "version": 2},
		"contentChanges": []map[string]any{{"text": brokenContract}},
	})
	if diags := h.waitForDiagnostics(); len(diags) == 0 {
		t.Fatalf("expected diagnostics after breaking the contract, got none")
	}
	h.notify("exit", nil)
}

func TestCompletionAfterSelfDot(t *testing.T) {
	h := startTestServer(t)
	h.request(1, "initialize", map[string]any{})
	h.waitForID(1)

	text := "contract Counter {\n    state:\n        value: u8\n\n    pub fn bump() {\n        self.\n    }\n}\n"
	h.notify("textDocument/didOpen", openDoc("file:///self.kg", text))
	// Drain the debounced diagnostics notification.
	h.waitForDiagnostics()

	h.request(2, "textDocument/completion", map[string]any{
		"textDocument": map[string]any{"uri": "file:///self.kg"},
		"position":     map[string]any{"line": 5, "character": 13},
	})
	resp := h.waitForID(2)
	items, ok := resp["result"].([]any)
	if !ok {
		t.Fatalf("completion result malformed: %v", resp)
	}
	found := map[string]bool{}
	for _, item := range items {
		m := item.(map[string]any)
		found[m["label"].(string)] = true
	}
	for _, want := range []string{"value", "address", "balance"} {
		if !found[want] {
			t.Errorf("expected completion item %q, items: %v", want, items)
		}
	}
	h.notify("exit", nil)
}

func TestCompletionKeywords(t *testing.T) {
	h := startTestServer(t)
	h.request(1, "initialize", map[string]any{})
	h.waitForID(1)
	h.notify("textDocument/didOpen", openDoc("file:///kw.kg", "contract A {\n    st\n"))
	h.waitForDiagnostics()

	h.request(2, "textDocument/completion", map[string]any{
		"textDocument": map[string]any{"uri": "file:///kw.kg"},
		"position":     map[string]any{"line": 1, "character": 8},
	})
	resp := h.waitForID(2)
	items, ok := resp["result"].([]any)
	if !ok {
		t.Fatalf("completion result malformed: %v", resp)
	}
	found := false
	for _, item := range items {
		m := item.(map[string]any)
		if m["label"] == "state" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected keyword completion 'state', got %v", items)
	}
	h.notify("exit", nil)
}

func TestHoverOnFunction(t *testing.T) {
	h := startTestServer(t)
	h.request(1, "initialize", map[string]any{})
	h.waitForID(1)
	h.notify("textDocument/didOpen", openDoc("file:///hover.kg", validContract))
	h.waitForDiagnostics()

	// "increment" is declared on line 8 (0-based) at columns 11..19.
	h.request(2, "textDocument/hover", map[string]any{
		"textDocument": map[string]any{"uri": "file:///hover.kg"},
		"position":     map[string]any{"line": 8, "character": 13},
	})
	resp := h.waitForID(2)
	result, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("hover result malformed: %v", resp)
	}
	contents, ok := result["contents"].(map[string]any)
	if !ok || contents["value"] == nil {
		t.Fatalf("hover contents malformed: %v", result)
	}
	value := contents["value"].(string)
	for _, want := range []string{"fn increment", "pub"} {
		if !strings.Contains(value, want) {
			t.Errorf("hover value missing %q: %s", want, value)
		}
	}
	h.notify("exit", nil)
}

func TestHoverOnStateVariable(t *testing.T) {
	h := startTestServer(t)
	h.request(1, "initialize", map[string]any{})
	h.waitForID(1)
	h.notify("textDocument/didOpen", openDoc("file:///hover2.kg", validContract))
	h.waitForDiagnostics()

	// "value" is declared on line 2 (0-based) under state:.
	h.request(2, "textDocument/hover", map[string]any{
		"textDocument": map[string]any{"uri": "file:///hover2.kg"},
		"position":     map[string]any{"line": 2, "character": 9},
	})
	resp := h.waitForID(2)
	result, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("hover result malformed: %v", resp)
	}
	contents := result["contents"].(map[string]any)
	value := contents["value"].(string)
	if !strings.Contains(value, "value: u8") {
		t.Errorf("hover value missing state variable type: %s", value)
	}
	h.notify("exit", nil)
}

func TestDocumentSymbol(t *testing.T) {
	h := startTestServer(t)
	h.request(1, "initialize", map[string]any{})
	h.waitForID(1)
	h.notify("textDocument/didOpen", openDoc("file:///sym.kg", validContract))
	h.waitForDiagnostics()

	h.request(2, "textDocument/documentSymbol", map[string]any{
		"textDocument": map[string]any{"uri": "file:///sym.kg"},
	})
	resp := h.waitForID(2)
	symbols, ok := resp["result"].([]any)
	if !ok {
		t.Fatalf("documentSymbol result malformed: %v", resp)
	}
	if len(symbols) == 0 {
		t.Fatalf("expected at least one symbol")
	}
	first := symbols[0].(map[string]any)
	if first["name"] != "Counter" {
		t.Errorf("expected first symbol Counter, got %v", first["name"])
	}
	children, _ := first["children"].([]any)
	names := map[string]bool{}
	for _, child := range children {
		m := child.(map[string]any)
		names[m["name"].(string)] = true
	}
	for _, want := range []string{"value", "init", "increment", "get"} {
		if !names[want] {
			t.Errorf("expected child symbol %q, got %v", want, children)
		}
	}
	h.notify("exit", nil)
}

func TestUnknownMethodReturnsError(t *testing.T) {
	h := startTestServer(t)
	h.request(1, "initialize", map[string]any{})
	h.waitForID(1)
	h.request(2, "textDocument/frobnicate", map[string]any{})
	resp := h.waitForID(2)
	if resp["error"] == nil {
		t.Fatalf("expected error response for unknown method, got %v", resp)
	}
	h.notify("exit", nil)
}

