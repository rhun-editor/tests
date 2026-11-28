#!/bin/sh
# Builds tests and runs the Python and JavaScript fixtures headlessly: pytest (tests/fixtures/pydemo,
# its .venv made with pytest and debugpy) and Vitest (tests/fixtures/jsdemo-vitest, its node_modules
# installed, or RHUN_TEST_NODE_MODULES naming a folder that holds vitest) and, with RHUN_TEST_JEST_MODULES
# naming a folder that holds jest, Jest (tests/fixtures/jsdemo-jest). usage: tests/run-py-js.sh [RHUN]
set -e
cd "$(dirname "$0")/.."
RHUN=${1:-$(command -v rhun || echo "$HOME/.local/bin/rhun")}
case "$(uname -s)-$(uname -m)" in
    Linux-x86_64) target=linux-x86_64 ;;
    Darwin-arm64) target=macos-arm64 ;;
    *) echo "no target for $(uname -s)-$(uname -m)"; exit 77 ;;
esac
work=$(mktemp -d)
trap '[ -n "$KEEP" ] || rm -rf "$work"' EXIT
dir=$work/exts/rhun-editor/tests
mkdir -p "$dir/bin" "$work/proj/py" "$work/proj/web" "$work/config/rhun"
CGO_ENABLED=0 go build -o "$dir/bin/tests-$target" .
sh tests/layout.sh "$dir"
cp -R tests/fixtures/pydemo/. "$work/proj/py/"
cp -R tests/fixtures/jsdemo-vitest/. "$work/proj/web/"
if [ -n "$RHUN_TEST_NODE_MODULES" ] && [ ! -d "$work/proj/web/node_modules" ]; then
    ln -s "$RHUN_TEST_NODE_MODULES" "$work/proj/web/node_modules"
fi
items=2
if [ -n "$RHUN_TEST_JEST_MODULES" ]; then
    mkdir -p "$work/proj/jest"
    cp -R tests/fixtures/jsdemo-jest/. "$work/proj/jest/"
    ln -s "$RHUN_TEST_JEST_MODULES" "$work/proj/jest/node_modules"
    items=3
fi
printf '[files]\nrestore_session = false\nrestore_project = false\n[updates]\ncheck = false\n[git]\nenabled = false\n[ui]\nsidebar = false\nagents_panel = false\n[editor]\ncursor_blink = false\n' > "$work/config/rhun/config"
cat > "$work/script" <<SCRIPT
wait 100
cmd testing
wait-test-items $items
cmd test_run_all
wait 1500
print-dialog
dialog yes
wait 1500
print-dialog
dialog yes
wait-tests
print-toast
print-test-runs
print-tests all
print-test-result tests py:py/tests/test_calc.py::test_greet
print-test-result tests js:web/calc.test.ts::add > fails on purpose
print-test-result tests js:jest/calc.test.js::add > fails on purpose
SCRIPT
HOME=$work XDG_CONFIG_HOME=$work/config XDG_STATE_HOME=$work/state \
    "$RHUN" "$work/proj" --headless 1000x600 --scale 1 --extensions "$work/exts" --script "$work/script" \
    > "$work/out.txt" 2>&1
fail=0
check() {
    if grep -qF -- "$1" "$work/out.txt"; then echo "ok   $1"; else echo "FAIL $1"; fail=1; fi
}
check "passed test_add id=py:py/tests/test_calc.py::test_add kind=test"
check "failed test_greet id=py:py/tests/test_calc.py::test_greet kind=test"
check "passed test_add_negative id=py:py/tests/test_calc.py::TestCalc::test_add_negative kind=test"
check "skipped test_later id=py:py/tests/test_calc.py::TestCalc::test_later kind=test"
check "passed test_add_zero id=py:py/tests/test_calc.py::CalcCase::test_add_zero kind=test"
check "passed [2-3] id=py:py/tests/test_calc.py::test_add_param[2-3] kind=test"
check "expected='Hello, rhun!' actual='Hello, rhun'"
check "passed adds two numbers id=js:web/calc.test.ts::add > adds two numbers kind=test"
check "failed fails on purpose id=js:web/calc.test.ts::add > fails on purpose kind=test"
check "expected=5 actual=4"
if [ -n "$RHUN_TEST_JEST_MODULES" ]; then
    check "passed adds two numbers id=js:jest/calc.test.js::add > adds two numbers kind=test"
    check "failed fails on purpose id=js:jest/calc.test.js::add > fails on purpose kind=test"
    check "skipped later id=js:jest/calc.test.js::later kind=test"
fi
if [ $fail != 0 ]; then
    cat "$work/out.txt"; echo "--- the extension's log:"; cat "$work"/state/rhun/extensions/*.log 2>/dev/null | tail -30
    exit 1
fi
