# Kottg

Kottg is a statically typed smart contract language and compiler for KodeChain. It compiles `.kg` source files to KodeChain VM bytecode.

## Try Kottg

Kottg requires Go 1.24 and the KodeChain engine at `../kodechain`, as configured in `go.mod`.

```sh
go build -o kottg .
./kottg -input contracts/SimpleStorage.kg -output SimpleStorage.bin
```

On Windows, run the generated `kottg.exe` instead of `./kottg`.

## A small contract

```kottg
contract Counter {
    state:
        value: u8

    pub fn increment() {
        self.value += 1
    }

    view fn get() -> u8 {
        return self.value
    }
}
```

## Why Kottg?

- **Static types:** Values must match their declared types; conversions are explicit with `as`.
- **Effect analysis:** Kottg reports state, event, external-call, staking, and context effects. `view` functions cannot write state or perform other forbidden effects.
- **Unsigned range checks:** Runtime checks protect `u8` through `u128`. Signed integer types are rejected until the backend supports them.
- **KodeChain support:** Contracts compile to VM bytecode and can use supported staking precompiles.
- **Agent-readable diagnostics:** `check --json` reports structured diagnostics and source locations.

## Check effects

```sh
./kottg check --json --effects-policy examples/SimpleStorage.effects.json contracts/SimpleStorage.kg
```

Schema version 2 includes inferred effects, diagnostics, bytecode size, and a SHA-256 `functionHash` of each declaration's canonical AST. A baseline comparison reports whether each hash changed, even when size and effects stayed the same. Version 1 baselines still compare effects and sizes; their hashes are marked unavailable. Gas is reported as `unknown` because Kottg has no validated static gas model. Effect policies are compile-time checks; they do not sandbox bytecode in the VM. Unlisted functions receive no effects, and `unknown` cannot be granted.

## Current scope

The backend emits one contract per bytecode output. Direct internal function calls are not supported yet and fail compilation. Check each contract before deployment and review its effects policy.

## Development

```sh
go test ./...
go vet ./...
make ci
```

`make ci` is the routine compiler gate. Run the full localnet check in a disposable Linux container with `make e2e-localnet-docker`; this is the preferred local E2E path. The native Windows runner remains available with `make e2e-localnet`, and its hosted Windows workflow is manual-only and has not been run on GitHub while hosted runner minutes are being conserved.

Docker Desktop or Docker Engine and a KodeChain checkout are required for the container run. By default, Kottg looks for the sibling `../kodechain`; set `KOTTG_KODECHAIN_DIR` to use a checkout elsewhere. Both source trees are mounted read-only, the host Go module cache is reused, generated keys stay in a temporary in-container `.local` filesystem, no localnet ports are exposed to the host, and Docker removes the container when the run ends. The runner checks that Go resolves the local module replacement to the mounted KodeChain checkout before starting.

## License

MIT
