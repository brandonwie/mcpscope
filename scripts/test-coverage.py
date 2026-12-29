#!/usr/bin/env python3
"""Measure the shipping Go packages and, on macOS, all three Swift product modules."""

import argparse
from collections import defaultdict
from contextlib import contextmanager
import json
import os
from pathlib import Path
import platform
import re
import subprocess
import sys
import tempfile


ROOT = Path(__file__).resolve().parents[1]
MAC = ROOT / "macos"
PRODUCTS = ("MCPScopeCore", "MCPScopeUI", "MCPScopeApp")
SUITES = ("smoke", "controllers", "scenes")


def run(*args, cwd=ROOT, env=None, capture=False, timeout=None):
    result = subprocess.run(args, cwd=cwd, env=env, check=True, text=True, timeout=timeout,
                            stdout=subprocess.PIPE if capture else None)
    return result.stdout.strip() if capture else None


@contextmanager
def isolated_home():
    # A short path leaves room for the socket. Resolve the host Go toolchain
    # before changing HOME, because a version manager may provide the binary.
    with tempfile.TemporaryDirectory(prefix="ms-cov-") as folder:
        home = Path(folder)
        toolchain = run("go", "env", "GOROOT", capture=True)
        env = dict(os.environ)
        for key in list(env):
            if key.startswith(("MCPSCOPE_", "GIT_CONFIG_", "LLVM_PROFILE_")) or key in {
                "GOCOVERDIR", "GOFLAGS", "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR",
            }:
                del env[key]
        env.update(HOME=folder, PATH=str(Path(toolchain) / "bin") + os.pathsep + env["PATH"],
                   GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1", GOMAXPROCS="3",
                   GOCACHE=run("go", "env", "GOCACHE", capture=True), GOPATH=str(home / "go"),
                   GOENV="off", GOWORK="off", GOTOOLCHAIN="local", CFFIXED_USER_HOME=folder,
                   GOMODCACHE=str(home / "go/pkg/mod"))
        for name, path in {
            "MCPSCOPE_HOME": ".mcpscope", "MCPSCOPE_STATE_DIR": ".mcpscope",
            "MCPSCOPE_MANIFEST": ".mcpscope/manifest.json", "CLAUDE_CONFIG_DIR": ".claude",
            "CODEX_HOME": ".codex", "GEMINI_CLI_HOME": ".gemini", "T3CODE_HOME": ".t3",
            "XDG_CONFIG_HOME": ".config", "XDG_STATE_HOME": ".local/state", "XDG_CACHE_HOME": ".cache",
        }.items():
            env[name] = str(home / path)
        yield env


def go_tests(out, env):
    packages = run("go", "list", "-deps", "-f", "{{if and .Module .Module.Main}}{{.ImportPath}}{{end}}",
                   "./cmd/mcpscope", env=env, capture=True).splitlines()
    if not packages:
        raise ValueError("no production Go packages found")
    profile = out / "go-tests.out"
    run("go", "test", "-p", "2", "-parallel", "2", "-count=1", "-timeout", "35m",
        "-covermode=atomic", "-coverpkg=" + ",".join(packages), "-coverprofile=" + str(profile),
        "./...", env=env)
    return profile, set(packages)


def go_blocks(profiles, combined):
    # go test writes the same instrumented blocks for many test binaries.
    # A block reached by two packages or an external process still counts once.
    blocks, hits = {}, {}
    for path in profiles:
        hits[path.stem] = set()
        found = False
        with path.open() as source:
            if not source.readline().startswith("mode: "):
                raise ValueError(f"missing Go coverage header in {path}")
            for line in source:
                found = True
                block, size, count = line.split()
                size, count = int(size), int(count)
                if size < 0 or count < 0:
                    raise ValueError(f"negative coverage count at {block}")
                previous, hit = blocks.get(block, (size, False))
                if previous != size:
                    raise ValueError(f"conflicting statement counts at {block}")
                blocks[block] = size, hit or count > 0
                if count:
                    hits[path.stem].add(block)
        if not found:
            raise ValueError(f"empty Go coverage profile: {path}")
    with combined.open("w") as output:
        print("mode: set", file=output)
        for block, (size, hit) in sorted(blocks.items()):
            print(block, size, int(hit), file=output)
    return blocks, hits


def select_sdk(env):
    # As in build-app.sh, try the default first. A CLT-only installation may
    # have a newer SDK that requires a SwiftUI compiler plug-in from Xcode.
    # /usr/bin/python3 can itself set SDKROOT to the default SDK. Only a
    # different SDK is an explicit selection that should skip the fallback.
    system = env.copy()
    requested = system.pop("SDKROOT", None)
    default = Path(run("xcrun", "--show-sdk-path", env=system, capture=True)).resolve()
    if requested and Path(requested).resolve() != default:
        return
    others = sorted(default.parent.glob("MacOSX[0-9]*.sdk"),
                    key=lambda path: tuple(map(int, re.findall(r"\d+", path.name))), reverse=True)
    probe = 'import SwiftUI\nstruct Probe: View { @State var on = false; var body: some View { Toggle("", isOn: $on) } }'
    for sdk in dict.fromkeys([default] + [path.resolve() for path in others]):
        env["SDKROOT"] = str(sdk)
        result = subprocess.run(["swiftc", "-j", "2", "-typecheck", "-target", platform.machine() + "-apple-macosx14.0", "-"],
                                input=probe, text=True, env=env, stderr=subprocess.PIPE)
        if result.returncode == 0:
            print("SwiftUI SDK:", sdk, flush=True)
            return
    raise ValueError("No installed SDK could compile SwiftUI. Set SDKROOT or select Xcode.\n" + result.stderr)


def swift_tests(work, out, env):
    binary = work / "mcpscope"
    counters = work / "counters"
    counters.mkdir()
    run("go", "build", "-p", "2", "-cover", "-covermode=atomic", "-o", binary,
        "./cmd/mcpscope", env=env)
    build = ["swift", "build", "-j", "2", "--enable-code-coverage", "--scratch-path", str(work / "swift")]
    run(*build, cwd=MAC, env=env)
    bins = Path(run(*build, "--show-bin-path", cwd=MAC, env=env, capture=True))
    app = build_app_checks(work, bins, env)
    smoke, scenes = bins / "mcpscope-swift-smoke", bins / "mcpscope-snapshots"
    commands = {"smoke": [smoke], "controllers": [app, "--background"], "scenes": [scenes, "--check"]}
    for label in SUITES:
        run_swift_suite(work, label, commands[label])
    # Exercise the Global review using real controls in the sample's own
    # windows. Merge this narrow, high-contrast pass into the scene suite.
    run_swift_suite(work, "scenes", [scenes, "--check", "--controls", "--contrast", "--size", "900x560",
                                     "window-global", "panel-global", "form-global"])
    run("go", "tool", "covdata", "textfmt", "-i=" + str(counters), "-o", out / "go-cli.out", env=env)
    return export_swift(work, out, bins, env)


def build_app_checks(work, bins, env):
    # Build the checks with the app's internal types, replacing only its entry
    # point. Include the real app below so the unrun entry point counts too.
    sources = sorted((MAC / "Sources" / "MCPScopeApp").glob("*.swift"))
    app = work / "app-checks"
    objects = []
    for target in ("MCPScopeUI", "MCPScopeCore"):
        single = bins / (target + ".o")
        objects += [single] if single.exists() else sorted((bins / (target + ".build")).glob("*.swift.o"))
    run("swiftc", "-j", "2", "-parse-as-library", "-profile-generate", "-profile-coverage-mapping",
        "-target", platform.machine() + "-apple-macosx14.0", "-package-name", "macos",
        "-module-name", "MCPScopeApp", "-I", bins, "-I", bins / "Modules",
        *[f for f in sources if f.name != "main.swift"], MAC / "Tests/AppChecks.swift",
        *objects, "-o", app, env=env)
    return app


def run_swift_suite(work, label, command):
    previous = set(work.glob(label + "-*.profraw"))
    with isolated_home() as isolated:
        # A fallback in a UI check must never discover the installed CLI.
        binary = str(work / "mcpscope")
        isolated.update(MCPSCOPE_BIN=binary if label == "smoke" else "/usr/bin/false",
                        MCPSCOPE_TEST_CLI=binary, GOCOVERDIR=str(work / "counters"),
                        LLVM_PROFILE_FILE=str(work / (label + "-%p.profraw")))
        run(*command, env=isolated, timeout=900)
    if not any(p.stat().st_size for p in work.glob(label + "-*.profraw") if p not in previous):
        raise ValueError(f"no Swift coverage for {label}")


def export_swift(work, out, bins, env):
    objects = [bins / "mcpscope-swift-smoke",
               "-object", bins / "mcpscope-snapshots", "-object", work / "app-checks",
               "-object", bins / "MCPScopeApp"]
    export = ["xcrun", "llvm-cov", "export", "-num-threads=2"]
    for label in (*SUITES, "all"):
        sources = work.glob("*.profraw" if label == "all" else label + "-*.profraw")
        name = "swift" if label == "all" else "swift-" + label
        prof = (out if label == "all" else work) / (name + ".profdata")
        run("xcrun", "llvm-profdata", "merge", "-sparse", "-num-threads=2", *sources, "-o", prof, env=env)
        text = run(*export, "-format=lcov", "-instr-profile=" + str(prof), *objects, env=env, capture=True)
        (out / (name + ".info")).write_text(text + "\n")
    native = run(*export, "-summary-only", "-instr-profile=" + str(out / "swift.profdata"), *objects, env=env, capture=True)
    (out / "swift-llvm.json").write_text(native + "\n")
    return out / "swift.info"


def protocols_only(path, env):
    # Protocol requirements have no bodies. LLVM omits such files entirely.
    tree = run("swiftc", "-frontend", "-dump-parse", path, env=env, capture=True)
    declarations = set(re.findall(r"^  \((\w+)", tree, re.MULTILINE))
    return "protocol" in declarations and declarations <= {"import_decl", "protocol"}


def swift_lines(text, sources):
    seen, lines = set(), {}
    current = None
    for row in text.splitlines():
        if row.startswith("SF:"):
            current = Path(row[3:]).resolve()
            if current in sources:
                seen.add(current)
        elif row.startswith("DA:") and current in sources:
            number, count, *_ = row[3:].split(",")
            key = current.relative_to(ROOT).as_posix(), int(number)
            lines[key] = lines.get(key, False) or int(count) > 0
    return lines, sources - seen


def swift_coverage(profile, env):
    sources = {p.resolve() for target in PRODUCTS for p in (MAC / "Sources" / target).rglob("*.swift")}
    lines, missing = swift_lines(profile.read_text(), sources)
    for path in sorted(missing):
        if not protocols_only(path, env):
            raise ValueError(f"Swift source file missing from coverage: {path}")
        print("No executable code (protocols only):", path.relative_to(ROOT))
    suites, union = {}, set()
    for label in SUITES:
        single, _ = swift_lines(profile.with_name("swift-" + label + ".info").read_text(), sources)
        if single.keys() != lines.keys():
            raise ValueError("inconsistent Swift coverage map for " + label)
        hit = {line for line, covered in single.items() if covered}
        union.update(hit)
        suites[label] = ratio(len(hit), len(lines))
    if union != {line for line, hit in lines.items() if hit}:
        raise ValueError("merged Swift coverage differs from the union of the three suites")
    return lines, suites


def changed_lines(base):
    files = defaultdict(set)
    if base:
        diff = run("git", "-c", "core.quotepath=false", "diff", "--no-ext-diff", "--no-renames",
                   "--dst-prefix=b/", "--unified=0", "--end-of-options", base,
                   "--", "*.go", "*.swift", capture=True)
        path = None
        for line in diff.splitlines():
            if line.startswith("diff --git "):
                path = None
            elif line.startswith("+++ b/"):
                path = line[6:]
            elif path and line.startswith("@@ "):
                start, length = re.search(r"\+(\d+)(?:,(\d+))?", line).groups()
                files[path].update(range(int(start), int(start) + int(length or 1)))
    return files


def ratio(hit, total):
    return {"covered": hit, "total": total, "percent": round(100 * hit / total, 3)}


def summarize(rows, changed, group):
    counts = defaultdict(lambda: [0, 0])
    for path, first, last, size, hit in rows:
        overlaps = path in changed and not changed[path].isdisjoint(range(first, last + 1))
        for label in ["total", group(path)] + (["changed"] if overlaps else []):
            counts[label][0] += size if hit else 0
            counts[label][1] += size
    if not counts["total"][1]:
        raise ValueError("empty coverage profile")
    return {label: ratio(hit, total) for label, (hit, total) in sorted(counts.items()) if total}


def report(out, profiles, packages, swift, base, minimum, env):
    module = run("go", "list", "-m", env=env, capture=True) + "/"
    changed = changed_lines(base)
    blocks, hits = go_blocks(profiles, out / "go.out")
    statements, seen = [], set()
    for block, (size, hit) in blocks.items():
        file, span = block.rsplit(":", 1)
        package = file.rsplit("/", 1)[0]
        if package not in packages or not file.startswith(module):
            raise ValueError("unexpected Go package: " + file)
        seen.add(package)
        first, last = (int(position.split(".")[0]) for position in span.split(","))
        statements.append((file[len(module):], first, last, size, hit))
    if packages - seen:
        raise ValueError("missing Go coverage: " + ", ".join(sorted(packages - seen)))
    totals = {"Go statements": summarize(statements, changed, lambda path: str(Path(path).parent))}
    total = totals["Go statements"]["total"]["total"]
    suites = {"Go statements": {key: ratio(sum(blocks[b][0] for b in covered), total) for key, covered in hits.items()}}
    if swift is not None:
        lines, suites["Swift lines"] = swift_coverage(swift, env)
        totals["Swift lines"] = summarize(((p, n, n, 1, hit) for (p, n), hit in lines.items()),
                                           changed, lambda path: path.split("/")[2])
    (out / "summary.json").write_text(json.dumps(totals, indent=2) + "\n")
    (out / "suites.json").write_text(json.dumps(suites, indent=2) + "\n")
    failed = False
    for metric, groups in totals.items():
        for kind in ("total", "changed"):
            if kind not in groups:
                if base:
                    print(f"{metric}, {kind}: no executable changes")
                continue
            covered, total = groups[kind]["covered"], groups[kind]["total"]
            print(f"{metric}, {kind}: {covered:,}/{total:,} ({100 * covered / total:.2f}%)")
            if minimum is not None and covered * 100 <= minimum * total:
                failed = True
    if failed:
        raise SystemExit(f"Coverage must be strictly above {minimum}%.")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go-only", action="store_true", help="omit macOS coverage and Swift-driven CLI calls")
    parser.add_argument("--base", help="also report Swift lines and Go blocks overlapping added lines since this Git ref")
    parser.add_argument("--require-above", type=int, choices=range(100), metavar="PERCENT",
                        help="fail unless each reported total and changed-code result exceeds this percentage")
    args = parser.parse_args()
    if not args.go_only and sys.platform != "darwin":
        parser.error("run on macOS or specify --go-only")
    build = ROOT / "build"
    build.mkdir(exist_ok=True)
    out = Path(tempfile.mkdtemp(prefix="coverage-", dir=build))
    print("Coverage reports:", out, flush=True)
    with tempfile.TemporaryDirectory(prefix="ms-build-") as folder, isolated_home() as env:
        # Check the desktop, toolchain and app first. A Mac failure should
        # surface before the long interruption and rollback tests in Go.
        swift = None
        if not args.go_only:
            select_sdk(env)
            swift = swift_tests(Path(folder), out, env)
        with isolated_home() as tests:
            profile, packages = go_tests(out, tests)
        profiles = [profile] if args.go_only else [profile, out / "go-cli.out"]
        report(out, profiles, packages, swift, args.base, args.require_above, env)


if __name__ == "__main__":
    main()
