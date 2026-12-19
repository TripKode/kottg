# Change Log

All notable changes to the Kottg VSCode extension will be documented in this file.

## [1.1.0] - 2026-12-19

### Added
- **Language Server Protocol support** via bundled `kottg-lsp` Go server (`cmd/kottg-lsp`)
- Real-time syntax and semantic diagnostics while typing (pushed via `textDocument/publishDiagnostics`)
- Context-aware completion: keywords, types, contract members after `self.`, context objects (`msg.`, `block.`, `tx.`, `precompiled.`)
- Hover information: function signatures, state variable types, events, structs, keywords
- Document symbol outline (contracts, functions, state, events, modifiers)
- New command: **Kottg: Restart Language Server**
- New setting: `kottgLsp.serverPath` (auto-detects `kottg-lsp.exe` in the workspace folder)
- New task: **Build Kottg LSP Server**
- New task: **Check Current Contract (Problems)** reports errors with file/line/column in the Problems panel

### Fixed
- Missing `themes/kottg-dark.json` referenced by the manifest (extension could fail to load)
- Broken problem matcher in `Compile Current Contract` task (captured line number as file name)
- "Compile All Example Contracts" task now uses PowerShell instead of bash on Windows

## [1.0.0] - 2025-11-14

### Added
- Initial release
- Syntax highlighting for .kg files
- 30+ code snippets for rapid development
- Auto-completion and bracket matching
- Comment support (line and block)
- Code folding
- VSCode tasks for compilation
- Debug configuration for compiler
- Language configuration with proper indentation
- Full TextMate grammar for Kottg syntax
- Support for all Kottg keywords and types
- Built-in variable highlighting (msg, block, tx, self)
- Precompiled function support
- Event and modifier highlighting

### Features
- Contract template snippets
- Function snippets (public, view, require)
- Statement snippets (if, loop, while, match)
- Validation snippets (assert, require, revert)
- Precompiled function snippets
- Full contract template with common patterns

### Tasks
- Build Kottg Compiler
- Compile Current Contract
- Compile with AST view
- Compile with Disassembly
- Compile with all options
- Compile all example contracts

### Configuration
- Auto file association for .kg files
- Proper tab and spacing configuration
- Exclude .bin files from search
- Go language server integration
