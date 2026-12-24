# Kottg Language Support for Visual Studio Code

Official Visual Studio Code extension for the Kottg programming language - KodeChain's smart contract language.

## Features

- **Syntax Highlighting** - Full syntax highlighting for Kottg language
- **Theme-aware language icon** - Kottg logo for light and dark VS Code themes
- **Code Snippets** - Quick snippets for common patterns
- **Real-time Diagnostics** - Syntax and semantic errors as you type, via the bundled language server (kottg-lsp)
- **Smart Auto-completion** - Keywords, types, contract members (`self.` state variables), context objects (`msg.`, `block.`, `tx.`, `precompiled.`)
- **Hover Information** - Function signatures, state variable types, event and struct fields
- **Document Outline** - Symbol navigation for contracts, functions, state and events
- **Bracket Matching** - Automatic bracket and quote pairing
- **Code Folding** - Fold/unfold code blocks
- **Comment Support** - Line and block comments

## Language Server

Real-time features are provided by `kottg-lsp`, a Go server that reuses the
Kottg compiler front end. Build it from the repository root:

```sh
# Windows
go build -o kottg-lsp.exe ./cmd/kottg-lsp

# macOS/Linux
go build -o kottg-lsp ./cmd/kottg-lsp
```

The extension auto-detects the binary in the workspace folder. You can also
point `kottgLsp.serverPath` (VS Code setting) at an explicit location, or run
the command **Kottg: Restart Language Server** after building it. Server
output is logged in the "Kottg Language Server" output channel.

## Installation

### From Source

1. Copy the `vscode-kottg` folder to your VSCode extensions directory:
   - **Windows**: `%USERPROFILE%\.vscode\extensions\`
   - **macOS**: `~/.vscode/extensions/`
   - **Linux**: `~/.vscode/extensions/`

2. Restart VSCode

### Quick Setup

```bash
# Windows
cp -r vscode-kottg %USERPROFILE%\.vscode\extensions\kottg-language-1.0.0

# macOS/Linux
cp -r vscode-kottg ~/.vscode/extensions/kottg-language-1.0.0
```

## Usage

### Compile Current File

1. Open a `.kg` file
2. Press `Ctrl+Shift+B` (or `Cmd+Shift+B` on macOS)
3. Select "Compile Current Contract"

### Available Tasks

- **Build Kottg Compiler** - Compile the compiler itself
- **Compile Current Contract** - Compile the currently open .kg file
- **Check Current Contract (Problems)** - Run `kottg check` and report syntax/semantic errors in the Problems panel with file, line and column
- **Compile Contract with AST** - Compile and show AST
- **Compile Contract with Disassembly** - Compile and show bytecode
- **Compile Contract (All Options)** - Compile with all debug options
- **Compile All Example Contracts** - Compile all contracts in contracts/

### Keyboard Shortcuts

- `Ctrl+Shift+B` - Build/Compile current contract
- `F5` - Debug compiler with current contract

## Snippets

Type these prefixes and press `Tab`:

### Contract Structure

- `contract` - Basic contract template
- `contractfull` - Full contract with common patterns
- `state` - State variables block
- `init` - Constructor function
- `struct` - Struct definition
- `event` - Event definition

### Functions

- `pubfn` - Public function
- `viewfn` - View function (read-only)
- `require` - Require modifier
- `onlyowner` - Only owner modifier template

### Statements

- `let` - Variable declaration
- `letmut` - Mutable variable
- `if` - If statement
- `ifelse` - If-else statement
- `loop` - Loop statement
- `while` - While loop
- `match` - Match statement
- `emit` - Emit event

### Validation

- `assert` - Assert statement
- `req` - Require statement
- `revert` - Revert statement

### Precompiled Functions

- `getstake` - Get validator stake
- `isvalidator` - Check if validator

## Syntax Highlighting

The extension provides comprehensive syntax highlighting for:

- **Keywords**: `contract`, `state`, `fn`, `pub`, `view`, etc.
- **Types**: `u256`, `address`, `bool`, `string`, etc.
- **Built-ins**: `msg`, `block`, `tx`, `precompiled`
- **Operators**: `+`, `-`, `==`, `&&`, etc.
- **Comments**: `//` and `/* */`
- **Strings**: `"..."` with escape sequences
- **Numbers**: Decimal and hexadecimal

## Example

Create a new file `MyContract.kg` and start typing:

```kottg
contract MyContract {
    state:
        owner: address
        balance: u256

    init(ownerAddr: address) {
        self.owner = ownerAddr
        self.balance = 0
    }

    pub fn deposit() {
        self.balance += msg.value
    }

    view fn getBalance() -> u256 {
        return self.balance
    }
}
```

## Language Server Distribution

The real-time features (diagnostics, completion, hover, symbols) are provided
by `kottg-lsp`, a Go language server. To keep the extension lightweight and
avoid shipping unsigned executables in the `.vsix`, the extension does **not**
bundle the binary. Instead:

1. On first activation, the extension downloads `kottg-lsp` automatically from
   [GitHub Releases](https://github.com/TripKode/kottg/releases) into
   `context.globalStorageUri` (one-time download per machine).
2. You can override the location with the `kottgLsp.serverPath` setting.
3. You can change the GitHub release tag with the `kottgLsp.releaseTag`
   setting (default: `v1.1.1`).

| Platform | Binary in GitHub Release |
|----------|--------------------------|
| Windows x64 | `kottg-lsp-win32-x64.exe` |
| Linux x64 | `kottg-lsp-linux-x64` |
| macOS x64 (Intel) | `kottg-lsp-darwin-x64` |
| macOS arm64 (Apple Silicon) | `kottg-lsp-darwin-arm64` |

To rebuild the binaries locally:

```sh
# Windows PowerShell
.\scripts\build-lsp.ps1

# macOS / Linux
./scripts/build-lsp.sh
```

## Publishing

The extension is published to two marketplaces:

### Visual Studio Marketplace (VS Code)

```sh
npm install -g @vscode/vsce
cd vscode-kottg
vsce publish patch     # produces and publishes kottg-language-1.1.1.vsix
```

### Open VSX (Cursor, Windsurf, VSCodium, and other compatible editors)

```sh
npm install -g ovsx
ovsx login
ovsx publish kottg-language-1.1.1.vsix
```

Both stores use the same `.vsix` produced by `vsce package`. The README and
CHANGELOG inside `vscode-kottg/` serve as the extension's store page.

## Configuration

The extension works with the workspace settings in `.vscode/settings.json`:

```json
{
    "files.associations": {
        "*.kg": "kottg"
    },
    "[kottg]": {
        "editor.tabSize": 4,
        "editor.insertSpaces": true
    }
}
```

## Troubleshooting

### Extension not working

1. Ensure the extension is in the correct folder
2. Restart VSCode
3. Check that `.kg` files are associated with "kottg" language

### Compilation errors

1. Ensure `kottg.exe` is built (`go build .`)
2. Check that the compiler is in the workspace root
3. Verify the contract syntax is correct

## Contributing

Contributions are welcome! Please see the main repository for guidelines.

## License

MIT License - see LICENSE file

## Links

- [Kottg Repository](https://github.com/TripKode/kottg)

---

Made with ❤️ for the KodeChain ecosystem
