# Testing MCPScope

Run the following from the root of a checkout. Use the Go version in `go.mod` or newer and Python 3.9 or newer.
The full check also needs a logged-in macOS desktop, Swift and the LLVM tools in Xcode or Command Line Tools.
The check uses invisible windows. It needs neither screen recording permission nor a signed-in server.

```sh
nice -n 10 python3 scripts/test-coverage.py --require-above 90
```

Use `--go-only` on Linux or to run only the Go tests. Add `--base origin/main` on a feature branch, or give the
commit from before the change, to check the changed code too. This compares the working tree with that Git
revision. Stage new files first so Git sees them. Set `SDKROOT` to select a specific macOS SDK.

The script builds in temporary directories. It gives the Go suite and each Mac check a separate home and agent
settings. The service check runs the newly built CLI against an empty catalog on an ephemeral loopback port.
It checks startup, recovery, restart, and shutdown without installing a login item or a system service.

## What runs

- The Go suite includes unit tests, integrations with temporary Git repositories and local servers, and command-line
  tests. The verification tests exercise the gateway, a local process, and a pause followed by a restore.
  Global checks also cover reconnecting a folder, adding a worktree, changing agents, and restoring an
  earlier backup without losing a saved project choice.
- The Swift smoke executable checks models, store behavior and the JSON contract with the Go CLI, including a
  repository import and restore. It checks Global with saved on and off choices using the actual helper,
  plus replacement consent, stale previews and an installation with no repositories using sample data.
- The AppKit checks build with the app's internal controllers and a separate entry point. They exercise windows,
  menus, and the service that the app starts. The real entry point stays in the coverage report.
- The scene checker mounts the sample screens in both appearances. Every scene checks that its content has a
  usable size. Selected scenarios also check controls and behavior, including server failures, search, confirmations
  and the position of a request after a refresh. It does not compare pixels.

The coverage run also checks Global at 900 × 560 with Increase Contrast. It presses labels and buttons
in the sample app’s own accessibility tree. The checks cover turning Global on and off, canceling,
changing agents, blocked files, changed accounts, and failures while previewing or applying. They use
synthetic data and send no mouse or keyboard events to the desktop.

To repeat this part with the same temporary home and SDK, run the following commands.

```sh
cd macos
nice -n 10 swift build -j 2 --product mcpscope-snapshots
"$(swift build --show-bin-path)/mcpscope-snapshots" --check --controls --contrast --size 900x560 window-global panel-global form-global
```

## Read the results

Each run prints a fresh directory under `build/coverage-*`. Keep the whole directory local. Raw profiles contain
source paths.

- `summary.json` reports Go statements by package and Swift executable lines by module. The threshold applies
  separately to each language total and to each changed-code total that exists. Exactly 90% fails
  `--require-above 90`. A package or module can still be below the threshold.
- `suites.json` shows how much of the same code each runner reached. Suites overlap. The Go packages mix
  test types, and the Swift smoke program includes both unit and end-to-end checks.
- `go.out` combines the shipping Go packages exercised by the Go tests and by the CLI invoked from Swift.
  Each distinct block contributes its statement count once. A changed block overlaps at least one added line.
  Run `go tool cover -func=PATH/TO/go.out` for a function breakdown.
- `swift.info` combines LLVM profiles for the Swift checks. A source line counts once across all binaries of the
  app, UI and core modules. A file containing only protocol declarations has no executable lines. The script
  checks this with the Swift parser when LLVM omits a file. `swift-llvm.json` retains LLVM's own file and function
  summaries, which can count several mappings on one source line.

Coverage shows which code ran. Look at the assertions and the untested paths before relying on it. The checks
leave real account authorization, login-item registration, system focus changes, and logout to manual testing.

For race detection, run `nice -n 10 go test -race -count=1 -p 2 -parallel 2 -timeout 35m ./...` separately
in an isolated home with temporary agent settings.
Run `python3 -B scripts/coverage_test.py` to check the accounting itself.
