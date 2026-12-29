import Foundation
import MCPScopeCore

// `CLIRunner` and `EventStream` with small scripts in place of the CLI.
extension MCPScopeSmoke {
    static func checkRunner() async throws {
        try await withFolder { folder in
            func cli(_ body: String) throws -> CLIRunner { try CLIRunner(binaryURL: script(body, in: folder)) }

            // One megabyte does not fit into a pipe. The old runner read stderr only after the end.
            let loud = try await cli("head -c 1000000 /dev/zero | tr '\\0' e >&2; head -c 300000 /dev/zero | tr '\\0' o").runRaw([])
            try expect(loud.count == 300_000, "all of stdout after a long stderr, not \(loud.count) bytes")

            do {
                _ = try await cli("echo 'mcpscope: no such repo' >&2; exit 3").runRaw([])
                try expect(false, "an error for exit code 3")
            } catch let CLIRunnerError.executionFailed(code, stderr) {
                try expect(code == 3 && stderr == "mcpscope: no such repo\n", "the exit code and stderr")
            }

            do {
                _ = try await cli("echo '{\"ok\": true, \"checks\": [{\"name\": 7}]}'").doctor()
                try expect(false, "an error for wrong JSON")
            } catch let CLIRunnerError.decodeFailed(text) {
                try expect(text.contains("name"), "the name of the field in: \(text)")
            }

            // It ignores SIGTERM, so only SIGKILL ends it.
            let begin = ContinuousClock.now
            do {
                _ = try await cli("trap '' TERM; for i in 1 2 3 4 5 6 7 8 9 10; do sleep 1; done").runRaw(["scan", "--json"], timeout: .milliseconds(200))
                try expect(false, "an error for a command that takes too long")
            } catch let CLIRunnerError.timedOut(command, seconds) {
                try expect(command == "scan" && seconds == 1, "the name of the slow command")
            }
            try expect(ContinuousClock.now - begin < .seconds(6), "a stopped command after its time limit")

            // This one puts things in order first, and it needs longer than most commands get.
            let ready = folder.appendingPathComponent("ready").path, done = folder.appendingPathComponent("done").path
            let tidy = try cli("trap \"kill \\$!; sleep 2.3; touch '\(done)'; exit 0\" TERM; sleep 30 & touch '\(ready)'; wait")
            let ending = Task { try await tidy.runRaw([], grace: .seconds(20)) }
            for _ in 0..<1000 where !FileManager.default.fileExists(atPath: ready) { try await Task.sleep(for: .milliseconds(10)) }
            ending.cancel()
            _ = await ending.result
            try expect(FileManager.default.fileExists(atPath: done), "a command that had the time to end well")
        }
    }

    static func checkCancellation() async throws {
        // Wait for the command itself. A fixed delay could cancel before it
        // started. Using exec leaves no second process holding the output pipes.
        func checkRead(_ name: String, _ read: @escaping @Sendable (CLIRunner) async throws -> Void) async throws {
            try await withFolder { folder in
                let ready = folder.appendingPathComponent("ready")
                let cli = try CLIRunner(binaryURL: script("echo $$ > '\(ready.path)'; exec /bin/sleep 10", in: folder))
                func pid() -> Int32? {
                    guard let text = try? String(contentsOf: ready, encoding: .utf8) else { return nil }
                    return Int32(text.trimmingCharacters(in: .whitespacesAndNewlines))
                }
                let reading = Task { try await read(cli) }
                defer { reading.cancel() }
                try await eventually("the start of \(name)") { pid() != nil }
                guard let child = pid(), child > 1, kill(child, 0) == 0 else {
                    throw Failure(description: "\(name) was not running before cancellation")
                }
                let begin = ContinuousClock.now
                reading.cancel()
                let answer = await reading.result
                let elapsed = ContinuousClock.now - begin
                guard case let .failure(error) = answer, error is CancellationError else {
                    throw Failure(description: "\(name) did not report a cancellation: \(answer)")
                }
                try expect(elapsed < .seconds(2), "\(name) to stop within two seconds, took \(elapsed)")
                try expect(kill(child, 0) == -1 && errno == ESRCH, "\(name) to leave no child process")
            }
        }
        try await checkRead("status") { _ = try await $0.status() }
        try await checkRead("adopt preview") { _ = try await $0.adopt(repoPath: "/tmp/web-app", dryRun: true) }
        try await checkRead("migration preview") { _ = try await $0.migrateHome(dryRun: true) }

        // A change never stops halfway.
        try await withFolder { folder in
            let ready = folder.appendingPathComponent("ready").path, mark = folder.appendingPathComponent("mark").path
            let writer = try CLIRunner(binaryURL: script("touch '\(ready)'; sleep 0.5; touch '\(mark)'", in: folder))
            let changing = Task { try await writer.renderAll() }
            try await eventually("a write in progress") { FileManager.default.fileExists(atPath: ready) }
            changing.cancel()
            _ = await changing.result
            try expect(FileManager.default.fileExists(atPath: mark), "a finished change after a cancellation")
        }
    }

    static func checkEventStream() async throws {
        try await withFolder { folder in
            let starts = folder.appendingPathComponent("starts").path
            let ends = folder.appendingPathComponent("ends").path
            let line = #"{"type":"%s","revision":%d,"instance_id":"a","topics":["config"]}"#
            // The first listener breaks after three events. The second one runs until its stdin closes.
            let cli = try script("""
            [ "$*" = "events --json --exit-on-stdin-close" ] || exit 2
            echo start >> '\(starts)'
            printf '\(line)\\n' hello 1
            if [ "$(wc -l < '\(starts)')" -eq 1 ]; then
              echo 'not json'
              printf '{"type":"change","revi'; sleep 0.1; printf 'sion":2,"topics":[]}\\n\(line)\\n' change 3
              echo 'broken pipe' >&2
              exit 1
            fi
            cat > /dev/null
            echo end >> '\(ends)'
            """, in: folder)
            let stream = EventStream(binaryURL: cli, backoff: .init(first: .milliseconds(50), longest: .milliseconds(100)))
            let hello = StreamEvent.hello(DaemonInfo(instanceID: "a", revision: 1))
            let expected: [StreamEvent] = [
                hello, .change(revision: 2, topics: []), .change(revision: 3, topics: ["config"]),
                .interrupted("broken pipe\n"), hello,
            ]
            var seen: [StreamEvent] = []
            for await event in stream.events() {
                seen.append(event)
                if seen.count == expected.count { break }
            }
            try expect(seen == expected, "the events in order, then a new listener, not: \(seen)")
            // Nobody reads the stream any more, so the listener gets the end of its stdin.
            try await eventually("a clean end of the listener") { FileManager.default.fileExists(atPath: ends) }
            try await Task.sleep(for: .milliseconds(300))
            let count = try String(contentsOfFile: starts, encoding: .utf8).split(separator: "\n").count
            try expect(count == 2, "no listener after the end, not \(count) starts")

            for old in ["unknown subcommand \"events\"", "unknown command \"events\". Did you mean \"serve\"?"] {
                let cli = try script("echo 'mcpscope: \(old)' >&2; exit 1", in: folder)
                var seen: [StreamEvent] = []
                for await event in EventStream(binaryURL: cli).events() { seen.append(event) }
                try expect(seen == [.unsupported], "one answer from an older CLI, not: \(seen)")
            }
        }
    }
}
