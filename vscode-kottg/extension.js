// Kottg language server client for VS Code.
//
// Spawns the kottg-lsp binary (built from ./cmd/kottg-lsp) and speaks
// JSON-RPC over stdio: document sync (full), pushed diagnostics,
// completion, hover and document symbols. Deliberately dependency-free.
'use strict';

const vscode = require('vscode');
const { spawn } = require('child_process');
const path = require('path');
const fs = require('fs');

let connection = null;
let diagnosticCollection = null;
let outputChannel = null;

// ---------------------------------------------------------------------------
// JSON-RPC connection over stdio
// ---------------------------------------------------------------------------

class JsonRpcConnection {
    constructor(proc) {
        this.proc = proc;
        this.nextId = 1;
        this.pending = new Map();
        this.notificationHandler = null;
        this.buffer = Buffer.alloc(0);
        this.closed = false;
        const self = this;

        proc.stdout.on('data', function (chunk) {
            self.buffer = Buffer.concat([self.buffer, chunk]);
            self.parseBuffer();
        });
        proc.stderr.on('data', function (data) {
            if (outputChannel) {
                outputChannel.appendLine('[server] ' + data.toString('utf8').trimEnd());
            }
        });
        proc.on('error', function (err) {
            outputChannel.appendLine('[server] error: ' + err.message);
        });
        proc.on('exit', function (code) {
            self.closed = true;
            if (connection === self) {
                connection = null;
            }
            self.pending.forEach(function (entry) {
                entry.reject(new Error('language server exited'));
            });
            self.pending.clear();
            if (outputChannel && code !== 0 && code !== null) {
                outputChannel.appendLine('[server] exited with code ' + code);
            }
        });
    }

    parseBuffer() {
        for (;;) {
            if (this.closed) return;
            let sepIndex = this.buffer.indexOf('\r\n\r\n');
            let sepLen = 4;
            if (sepIndex < 0) {
                sepIndex = this.buffer.indexOf('\n\n');
                sepLen = 2;
            }
            if (sepIndex < 0) return;
            const headerText = this.buffer.slice(0, sepIndex).toString('ascii');
            let contentLength = -1;
            headerText.split(/\r?\n/).forEach(function (line) {
                const match = /^Content-Length:\s*(\d+)$/i.exec(line.trim());
                if (match) contentLength = parseInt(match[1], 10);
            });
            if (contentLength < 0) {
                this.buffer = this.buffer.slice(sepIndex + sepLen);
                continue;
            }
            if (this.buffer.length < sepIndex + sepLen + contentLength) return;
            const body = this.buffer.slice(sepIndex + sepLen, sepIndex + sepLen + contentLength);
            this.buffer = this.buffer.slice(sepIndex + sepLen + contentLength);
            let message;
            try {
                message = JSON.parse(body.toString('utf8'));
            } catch (err) {
                outputChannel.appendLine('[server] malformed message: ' + err.message);
                continue;
            }
            this.dispatch(message);
        }
    }

    dispatch(message) {
        if (message.id !== undefined && message.id !== null &&
            (message.result !== undefined || message.error !== undefined)) {
            const entry = this.pending.get(message.id);
            if (entry) {
                this.pending.delete(message.id);
                if (message.error) {
                    entry.reject(new Error(message.error.message || 'request failed'));
                } else {
                    entry.resolve(message.result);
                }
            }
            return;
        }
        if (message.method && this.notificationHandler) {
            this.notificationHandler(message);
        }
    }

    send(message) {
        if (this.closed || !this.proc.stdin.writable) return;
        const body = Buffer.from(JSON.stringify(message), 'utf8');
        const header = Buffer.from('Content-Length: ' + body.length + '\r\n\r\n', 'ascii');
        this.proc.stdin.write(Buffer.concat([header, body]));
    }

    request(method, params) {
        const self = this;
        return new Promise(function (resolve, reject) {
            const id = self.nextId++;
            const timer = setTimeout(function () {
                if (self.pending.has(id)) {
                    self.pending.delete(id);
                    reject(new Error(method + ' timed out'));
                }
            }, 15000);
            self.pending.set(id, {
                resolve: function (value) { clearTimeout(timer); resolve(value); },
                reject: function (err) { clearTimeout(timer); reject(err); }
            });
            self.send({ jsonrpc: '2.0', id: id, method: method, params: params });
        });
    }

    notify(method, params) {
        this.send({ jsonrpc: '2.0', method: method, params: params });
    }

    dispose() {
        this.closed = true;
        try { this.proc.stdin.end(); } catch (e) { /* ignore */ }
        try { this.proc.kill(); } catch (e) { /* ignore */ }
    }
}

// ---------------------------------------------------------------------------
// Server lifecycle
// ---------------------------------------------------------------------------

function platformDir() {
    const plat = process.platform;
    const arch = process.arch;
    if (plat === 'win32') return 'win32-x64';
    if (plat === 'linux') return 'linux-x64';
    if (plat === 'darwin') return arch === 'arm64' ? 'darwin-arm64' : 'darwin-x64';
    return null;
}

function exeName() {
    return process.platform === 'win32' ? 'kottg-lsp.exe' : 'kottg-lsp';
}

function findServerPath(extensionPath) {
    // 1. Respect an explicit user override.
    const configured = vscode.workspace.getConfiguration('kottgLsp').get('serverPath');
    if (configured) return configured;

    // 2. Use the precompiled binary shipped inside the extension (Option A).
    const dir = platformDir();
    if (dir && extensionPath) {
        const candidate = path.join(extensionPath, 'bin', dir, exeName());
        if (fs.existsSync(candidate)) return candidate;
    }

    // 3. Fallback: look in the workspace folder (for local development).
    const folders = vscode.workspace.workspaceFolders || [];
    for (const folder of folders) {
        const candidate = path.join(folder.uri.fsPath, exeName());
        if (fs.existsSync(candidate)) return candidate;
    }
    return null;
}

function startServer(extensionPath) {
    const serverPath = findServerPath(extensionPath);
    if (!serverPath) {
        outputChannel.appendLine('kottg-lsp not found; LSP features disabled.');
        outputChannel.appendLine('   - Set kottgLsp.serverPath to an executable, or');
        outputChannel.appendLine('   - Reinstall the extension (binaries ship under extension bin/).');
        vscode.window
            .showErrorMessage(
                'Kottg: language server not found. Set kottgLsp.serverPath or reinstall the extension.',
                'Open Settings'
            )
            .then(function (choice) {
                if (choice === 'Open Settings') {
                    vscode.commands.executeCommand('workbench.action.openSettings', 'kottgLsp');
                }
            });
        return;
    }

    outputChannel.appendLine('Starting language server: ' + serverPath);
    // Ensure the binary is executable on POSIX systems.
    if (process.platform !== 'win32') {
        try { fs.chmodSync(serverPath, 0o755); } catch (e) { /* ignore */ }
    }
    const proc = spawn(serverPath, [], { windowsHide: true });
    connection = new JsonRpcConnection(proc);
    connection.notificationHandler = onServerNotification;

    const folders = vscode.workspace.workspaceFolders;
    const rootUri = folders && folders.length > 0 ? folders[0].uri.toString() : null;

    connection.request('initialize', {
        processId: process.pid,
        clientInfo: { name: 'vscode-kottg', version: '1.1.0' },
        rootUri: rootUri,
        capabilities: {}
    }).then(function () {
        connection.notify('initialized', {});
        outputChannel.appendLine('Language server ready.');
        vscode.workspace.textDocuments.forEach(function (doc) {
            if (doc.languageId === 'kottg') sendDidOpen(doc);
        });
    }).catch(function (err) {
        outputChannel.appendLine('initialize failed: ' + err.message);
        if (connection) {
            connection.dispose();
            connection = null;
        }
    });
}

function stopServer() {
    if (!connection) return;
    const old = connection;
    connection = null;
    try {
        old.request('shutdown', {}).catch(function () { /* ignore */ });
        old.notify('exit', {});
    } catch (e) { /* ignore */ }
    setTimeout(function () { old.dispose(); }, 300);
}

// ---------------------------------------------------------------------------
// Notifications and providers
// ---------------------------------------------------------------------------

function onServerNotification(message) {
    if (message.method !== 'textDocument/publishDiagnostics') return;
    const params = message.params || {};
    const uri = vscode.Uri.parse(params.uri);
    const diagnostics = (params.diagnostics || []).map(function (d) {
        const range = new vscode.Range(
            d.range.start.line, d.range.start.character,
            d.range.end.line, d.range.end.character
        );
        let severity = vscode.DiagnosticSeverity.Error;
        if (d.severity === 2) severity = vscode.DiagnosticSeverity.Warning;
        else if (d.severity === 3) severity = vscode.DiagnosticSeverity.Information;
        else if (d.severity === 4) severity = vscode.DiagnosticSeverity.Hint;
        const diagnostic = new vscode.Diagnostic(range, d.message, severity);
        if (d.code) diagnostic.code = d.code;
        diagnostic.source = d.source || 'kottg';
        return diagnostic;
    });
    diagnosticCollection.set(uri, diagnostics);
}

function sendDidOpen(doc) {
    if (!connection) return;
    connection.notify('textDocument/didOpen', {
        textDocument: {
            uri: doc.uri,
            languageId: doc.languageId,
            version: doc.version,
            text: doc.getText()
        }
    });
}

const COMPLETION_KIND_MAP = {
    1: vscode.CompletionItemKind.Text,
    2: vscode.CompletionItemKind.Method,
    3: vscode.CompletionItemKind.Function,
    4: vscode.CompletionItemKind.Constructor,
    5: vscode.CompletionItemKind.Field,
    6: vscode.CompletionItemKind.Variable,
    7: vscode.CompletionItemKind.Class,
    8: vscode.CompletionItemKind.Interface,
    9: vscode.CompletionItemKind.Module,
    10: vscode.CompletionItemKind.Property,
    11: vscode.CompletionItemKind.Unit,
    12: vscode.CompletionItemKind.Value,
    13: vscode.CompletionItemKind.Enum,
    14: vscode.CompletionItemKind.Keyword,
    15: vscode.CompletionItemKind.Constant,
    22: vscode.CompletionItemKind.Class,
    23: vscode.CompletionItemKind.Variable,
    24: vscode.CompletionItemKind.Operator,
    25: vscode.CompletionItemKind.TypeParameter
};

function mapCompletions(items) {
    if (!Array.isArray(items)) return [];
    return items.map(function (item) {
        const completion = new vscode.CompletionItem(
            item.label,
            COMPLETION_KIND_MAP[item.kind] || vscode.CompletionItemKind.Text
        );
        if (item.detail) completion.detail = item.detail;
        if (item.documentation) completion.documentation = new vscode.MarkdownString(item.documentation);
        completion.insertText = item.label;
        return completion;
    });
}

function mapHover(hover) {
    if (!hover || !hover.contents || !hover.contents.value) return null;
    return new vscode.Hover(new vscode.MarkdownString(hover.contents.value));
}

function mapSymbolKind(kind) {
    // LSP SymbolKind values map 1:1 onto VS Code SymbolKind minus one.
    if (typeof kind === 'number' && kind >= 1 && kind <= 26) return kind - 1;
    return 0; // File fallback
}

function mapSymbols(symbols) {
    if (!Array.isArray(symbols)) return [];
    return symbols.map(function (symbol) {
        const range = new vscode.Range(
            symbol.range.start.line, symbol.range.start.character,
            symbol.range.end.line, symbol.range.end.character
        );
        let selectionRange = range;
        if (symbol.selectionRange) {
            selectionRange = new vscode.Range(
                symbol.selectionRange.start.line, symbol.selectionRange.start.character,
                symbol.selectionRange.end.line, symbol.selectionRange.end.character
            );
        }
        const mapped = new vscode.DocumentSymbol(
            symbol.name,
            symbol.detail || '',
            mapSymbolKind(symbol.kind),
            range,
            selectionRange
        );
        if (symbol.children) mapped.children = mapSymbols(symbol.children);
        return mapped;
    });
}

// ---------------------------------------------------------------------------
// Activation
// ---------------------------------------------------------------------------

function activate(context) {
    outputChannel = vscode.window.createOutputChannel('Kottg Language Server');
    diagnosticCollection = vscode.languages.createDiagnosticCollection('kottg');
    context.subscriptions.push(outputChannel, diagnosticCollection);

    context.subscriptions.push(
        vscode.languages.registerCompletionItemProvider(
            { language: 'kottg' },
            {
                provideCompletionItems: function (document, position) {
                    if (!connection) return [];
                    return connection.request('textDocument/completion', {
                        textDocument: { uri: document.uri },
                        position: { line: position.line, character: position.character }
                    }).then(mapCompletions, function () { return []; });
                }
            },
            '.'
        )
    );

    context.subscriptions.push(
        vscode.languages.registerHoverProvider({ language: 'kottg' }, {
            provideHover: function (document, position) {
                if (!connection) return null;
                return connection.request('textDocument/hover', {
                    textDocument: { uri: document.uri },
                    position: { line: position.line, character: position.character }
                }).then(mapHover, function () { return null; });
            }
        })
    );

    context.subscriptions.push(
        vscode.languages.registerDocumentSymbolProvider({ language: 'kottg' }, {
            provideDocumentSymbols: function (document) {
                if (!connection) return [];
                return connection.request('textDocument/documentSymbol', {
                    textDocument: { uri: document.uri }
                }).then(mapSymbols, function () { return []; });
            }
        })
    );

    context.subscriptions.push(
        vscode.workspace.onDidOpenTextDocument(function (doc) {
            if (doc.languageId === 'kottg') sendDidOpen(doc);
        }),
        vscode.workspace.onDidChangeTextDocument(function (event) {
            if (connection && event.document.languageId === 'kottg') {
                connection.notify('textDocument/didChange', {
                    textDocument: { uri: event.document.uri, version: event.document.version },
                    contentChanges: [{ text: event.document.getText() }]
                });
            }
        }),
        vscode.workspace.onDidCloseTextDocument(function (doc) {
            if (doc.languageId === 'kottg') {
                if (connection) {
                    connection.notify('textDocument/didClose', { textDocument: { uri: doc.uri } });
                }
                diagnosticCollection.delete(vscode.Uri.parse(doc.uri));
            }
        }),
        vscode.commands.registerCommand('kottg.restartLanguageServer', function () {
            stopServer();
            startServer();
        }),
        vscode.workspace.onDidChangeConfiguration(function (event) {
            if (event.affectsConfiguration('kottgLsp.serverPath')) {
                stopServer();
                startServer();
            }
        })
    );

    startServer(context.extensionPath);
}

function deactivate() {
    stopServer();
}

module.exports = { activate, deactivate };