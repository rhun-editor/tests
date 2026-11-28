#!/bin/sh
# Debugging tests through the Debug extension (rhun-editor/debug, its folder in RHUN_TEST_DEBUG_EXT):
# a pytest test under debugpy and a Vitest test under js-debug (with RHUN_TEST_NODE_MODULES) stop at a
# breakpoint and report their results; without the Debug extension the run says what to install.
# usage: tests/run-debug.sh [RHUN]
set -e
cd "$(dirname "$0")/.."
RHUN=${1:-$(command -v rhun || echo "$HOME/.local/bin/rhun")}
DEBUG_EXT=${RHUN_TEST_DEBUG_EXT:-../debug}
target=macos-arm64
[ "$(uname -s)" = Linux ] && target=linux-x86_64
work=$(cd "$(mktemp -d)" && pwd -P)
trap '[ -n "$KEEP" ] || rm -rf "$work"' EXIT
tests=$work/exts/rhun-editor/tests
debug=$work/exts/rhun-editor/debug
mkdir -p "$tests/bin" "$debug/bin" "$work/proj" "$work/config/rhun"
CGO_ENABLED=0 go build -o "$tests/bin/tests-$target" .
sh tests/layout.sh "$tests"
(cd "$DEBUG_EXT" && CGO_ENABLED=0 go build -o "$debug/bin/debug-$target" . && sh tests/layout.sh "$debug")
cp -R tests/fixtures/pydemo/. "$work/proj/"
# rhun takes its PATH from a login shell in the test's HOME: the one running this, after path_helper
# (and rustup's and cargo's homes, which default to the real HOME's)
printf 'export PATH="%s"\nexport RUSTUP_HOME="%s"\nexport CARGO_HOME="%s"\n' "$PATH" \
    "${RUSTUP_HOME:-$HOME/.rustup}" "${CARGO_HOME:-$HOME/.cargo}" > "$work/.zprofile"
printf '[files]\nrestore_session = false\nrestore_project = false\n[updates]\ncheck = false\n[git]\nenabled = false\n[ui]\nsidebar = false\nagents_panel = false\n[editor]\ncursor_blink = false\n' > "$work/config/rhun/config"
run() { # script lines on stdin -> out.txt
    cat > "$work/script"
    HOME=$work XDG_CONFIG_HOME=$work/config XDG_STATE_HOME=$work/state \
        "$RHUN" "$work/proj" --headless 1000x600 --scale 1 --extensions "$work/exts" --script "$work/script" \
        > "$work/out.txt" 2>&1
}
fail=0
check() {
    if grep -qF -- "$1" "$work/out.txt"; then echo "ok   $1"; else echo "FAIL $1"; fail=1; fi
}
run <<SCRIPT
wait 100
cmd testing
wait-test-items 1
test-expand tests pyroot:.
wait 300
test-expand tests py:tests/test_calc.py
wait 300
bp $work/proj/calc/__init__.py 2
test-select tests py:tests/test_calc.py::test_add
test-action debug
wait 2000
dialog yes
wait 2000
dialog yes
wait-debug paused 60000
wait 300
print-debug
print-vars
bp-clear
debug-continue
wait-debug ended 60000
wait-tests
print-tests all
print-results-view
SCRIPT
check "type=python state=paused reason=breakpoint"
check "a = 1 : int"
check "passed test_add id=py:tests/test_calc.py::test_add kind=test"
check "test-results hidden"     # a debug run is the Debug tab's, not Test Results'
# Test Results' Rerun repeats its own run, not the newer debug run (that is the Debug tab's)
run <<SCRIPT
wait 100
cmd testing
wait-test-items 1
test-expand tests pyroot:.
wait 300
test-expand tests py:tests/test_calc.py
wait 300
test-select tests py:tests/test_calc.py::test_add
test-action run
wait 1500
dialog yes
wait-tests
test-action debug
wait 2000
dialog yes
wait 2000
dialog yes
wait-debug ended 60000
wait-tests
results-rerun
wait 500
wait-tests
print-test-runs
SCRIPT
check "run=3 ext=rhun-editor/tests profile=run state=ended passed=1"
# a Vitest test (when node_modules with vitest and js-debug are at hand)
if [ -n "$RHUN_TEST_NODE_MODULES" ] && [ -d "$HOME/.local/share/rhun-js-debug/js-debug" ]; then
    mkdir -p "$work/proj/web" "$work/.local/share/rhun-js-debug"
    cp -R tests/fixtures/jsdemo-vitest/. "$work/proj/web/"
    ln -s "$RHUN_TEST_NODE_MODULES" "$work/proj/web/node_modules"
    ln -s "$HOME/.local/share/rhun-js-debug/js-debug" "$work/.local/share/rhun-js-debug/js-debug"
    run <<SCRIPT
wait 100
cmd testing
wait-test-items 2
test-expand tests jspkg:web
wait 300
test-expand tests js:web/calc.test.ts
wait 300
test-expand tests js:web/calc.test.ts::add
wait 300
bp $work/proj/web/calc.ts 2
test-select tests js:web/calc.test.ts::add > adds two numbers
test-action debug
wait 2000
dialog yes
wait 2000
dialog yes
wait-debug paused 90000
wait 500
print-debug
print-vars
bp-clear
debug-continue
wait-debug ended 90000
wait-tests
print-tests all
SCRIPT
    check "state=paused reason=breakpoint"
    check "a = 1"
    check "passed adds two numbers id=js:web/calc.test.ts::add > adds two numbers kind=test"
    check "notrun fails on purpose id=js:web/calc.test.ts::add > fails on purpose kind=test"
    rm -rf "$work/proj/web"
fi
# a Jest test under js-debug (with RHUN_TEST_JEST_MODULES naming a folder that holds jest)
if [ -n "$RHUN_TEST_JEST_MODULES" ] && [ -d "$HOME/.local/share/rhun-js-debug/js-debug" ]; then
    mkdir -p "$work/proj/jest" "$work/.local/share/rhun-js-debug"
    cp -R tests/fixtures/jsdemo-jest/. "$work/proj/jest/"
    ln -s "$RHUN_TEST_JEST_MODULES" "$work/proj/jest/node_modules"
    [ -e "$work/.local/share/rhun-js-debug/js-debug" ] || ln -s "$HOME/.local/share/rhun-js-debug/js-debug" "$work/.local/share/rhun-js-debug/js-debug"
    run <<SCRIPT
wait 100
cmd testing
wait-test-items 2
test-expand tests jspkg:jest
wait 300
test-expand tests js:jest/calc.test.js
wait 300
test-expand tests js:jest/calc.test.js::add
wait 300
bp $work/proj/jest/calc.js 2
test-select tests js:jest/calc.test.js::add > adds two numbers
test-action debug
wait 2000
dialog yes
wait 2000
dialog yes
wait-debug paused 90000
wait 500
print-debug
print-vars
bp-clear
debug-continue
wait-debug ended 90000
wait-tests
print-tests all
SCRIPT
    check "state=paused reason=breakpoint"
    check "a = 1 : number"
    check "passed adds two numbers id=js:jest/calc.test.js::add > adds two numbers kind=test"
    check "notrun fails on purpose id=js:jest/calc.test.js::add > fails on purpose kind=test"
    rm -rf "$work/proj/jest"
fi
# a Go test under Delve and a Rust test under lldb-dap (when dlv, cargo and lldb-dap are at hand)
if command -v go >/dev/null && { command -v dlv >/dev/null || [ -x "$HOME/go/bin/dlv" ]; }; then
    mkdir -p "$work/proj/gomod"
    cp -R tests/fixtures/godemo/. "$work/proj/gomod/"
    run <<SCRIPT
wait 100
cmd testing
wait-test-items 2
test-expand tests gomod:example.com/demo
wait 1500
test-expand tests go:example.com/demo/calc
wait 500
bp $work/proj/gomod/calc/calc.go 11
test-select tests go:example.com/demo/calc.TestGreet
test-action debug
wait 2000
dialog yes
wait 2000
dialog yes
wait-debug paused 90000
wait 500
print-debug
print-vars
bp-clear
debug-continue
wait-debug ended 90000
wait-tests
print-tests all
SCRIPT
    check "type=go state=paused reason=breakpoint"
    check 'name = "rhun"'
    check "failed TestGreet id=go:example.com/demo/calc.TestGreet kind=test"
    rm -rf "$work/proj/gomod"
fi
if command -v cargo >/dev/null && { command -v lldb-dap >/dev/null || xcrun -f lldb-dap >/dev/null 2>&1; }; then
    mkdir -p "$work/proj/rs"
    cp -R tests/fixtures/rsdemo/. "$work/proj/rs/"
    run <<SCRIPT
wait 100
cmd testing
wait-test-items 2
test-expand tests cargo:demo
wait 1500
test-expand tests cargo:demo:lib
wait 500
bp $work/proj/rs/src/lib.rs 2
test-select tests cargo:demo:lib:tests::adds
test-action debug
wait 2000
dialog yes
wait 2000
dialog yes
wait-debug paused 180000
wait 500
print-debug
print-vars
bp-clear
debug-continue
wait-debug ended 90000
wait-tests
print-tests all
SCRIPT
    check "type=c state=paused reason=breakpoint"
    check "a = 1"
    check "passed tests::adds id=cargo:demo:lib:tests::adds kind=test"
    rm -rf "$work/proj/rs"
fi
# without the Debug extension: the tests still run, debugging says what to install
rm -rf "$debug"
run <<SCRIPT
wait 100
cmd testing
wait-test-items 1
test-expand tests pyroot:.
wait 300
test-expand tests py:tests/test_calc.py
wait 300
test-select tests py:tests/test_calc.py::test_add
test-action debug
wait 2000
print-toast
test-action run
wait 1500
dialog yes
wait-tests
print-tests all
SCRIPT
check "toast=Debugging needs a debugger for python: install rhun-editor/debug"
check "passed test_add id=py:tests/test_calc.py::test_add kind=test"
if [ $fail != 0 ]; then
    cat "$work/out.txt"; echo "--- logs:"; tail -20 "$work"/state/rhun/extensions/*.log 2>/dev/null
    exit 1
fi
