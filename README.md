# tests

Go, Rust, Python and JavaScript/TypeScript tests in rhun's Testing view: run, debug, results with failure messages, an
expected/actual diff, and coverage tints.

- **Go**: every module (`go.mod`) in the project, its packages with `_test.go` files and their
  `TestXxx`, `BenchmarkXxx`, `FuzzXxx` and `ExampleXxx` (with an output comment) functions; subtests
  appear as they run. Runs are `go test -json`; coverage is `-coverprofile`.
- **Rust**: every Cargo package, its library, binary and `tests/` targets and their `#[test]`
  functions. Runs are `cargo test`; coverage needs
  [cargo-llvm-cov](https://github.com/taiki-e/cargo-llvm-cov).
- **Python**: pytest or unittest (`python_runner`, auto by default), in the project's `.venv` when
  it has one; test functions, classes and parametrized cases.
- **JavaScript/TypeScript**: Jest or Vitest, from each `package.json` that uses one; `describe`
  blocks and their tests.

Debug (`d`, the gutter's ▶ menu, or Debug Test at Cursor) runs the test under the debuggers of
the [Debug extension](https://github.com/rhun-editor/debug): Delve for Go, lldb-dap for Rust,
debugpy for Python, js-debug for JavaScript and TypeScript. Without it the tests still run, and
Debug says what to install. Cancel stops the session.

Install it from rhun: the extensions button in the title bar, **Install from GitHub…**, then
`rhun-editor/tests`. It needs rhun 0.18 (protocol 1.1, feature `tests`), and Go or Cargo for
the projects you test.

## Settings

- **Extra go test flags** (`go_flags`): added to every `go test`, for example `-race` or
  `-count=1`.
- **Extra cargo test flags** (`cargo_flags`): added to every `cargo test`, for example
  `--features full`.
- **Python test runner** (`python_runner`): auto, pytest or unittest.
- **Extra pytest flags** (`pytest_flags`): added to every pytest command, for example `-x`.

## Needs

Documents and project read (the test files and modules). Tests: rhun starts `go`, `cargo`,
`python` and `node` for
it as you, in your project, during the test runs you start; the first run in a project asks you
once. Debug: the debuggers above, for a test run with the debug profile.

## Build and test

```sh
go test ./...           # discovery and the go test, cargo and coverage readers
tests/run.sh [RHUN]     # headless: discovery, a run with its failures and Go coverage
tests/run-py-js.sh      # headless: pytest, unittest, Vitest (and Jest with RHUN_TEST_JEST_MODULES)
tests/run-debug.sh      # headless: debugging each language's test through the Debug extension
tests/check.sh          # the protocol's conformance checker
```

`tests/run.sh` runs the fixtures in `tests/fixtures` (a Go module, and a Cargo package when
`cargo` is on `PATH`). A tag `vX.Y.Z` equal to `version` in `extension.ini` builds Linux, macOS
and Windows and publishes what Install from GitHub takes. The protocol:
[feature tests](https://rhun.app/extensions/v1.1/).
