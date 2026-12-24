import Foundation

/// Listens to `mcpscope events` for as long as somebody reads the stream.
///
/// The listener process ends by itself when its stdin closes. The app holds the other
/// end, so a crashed or killed app leaves no process behind.
public struct EventStream: Sendable {
    /// How long to wait before a new listener starts. The pause doubles up to `longest`
    /// and starts again at `first` after a listener that ran for a while.
    public struct Backoff: Sendable {
        public var first: Duration
        public var longest: Duration

        public init(first: Duration = .milliseconds(250), longest: Duration = .seconds(30)) {
            self.first = first
            self.longest = longest
        }
    }

    private let binaryURL: URL
    private let environment: [String: String]?
    private let backoff: Backoff

    public init(binaryURL: URL, environment: [String: String]? = nil, backoff: Backoff = Backoff()) {
        self.binaryURL = binaryURL
        self.environment = environment
        self.backoff = backoff
    }

    /// Starts a listener. Cancel the task that reads the stream, or drop the stream, to end it.
    public func events() -> AsyncStream<StreamEvent> {
        AsyncStream { continuation in
            let listener = Task.detached(priority: .utility) {
                await listen(continuation)
                continuation.finish()
            }
            continuation.onTermination = { _ in listener.cancel() }
        }
    }

    private func listen(_ out: AsyncStream<StreamEvent>.Continuation) async {
        var pause = backoff.first
        while !Task.isCancelled {
            let started = ContinuousClock.now
            let child = ChildProcess(binaryURL, ["events", "--json", "--exit-on-stdin-close"],
                                     environment: environment, holdsInputOpen: true)
            let lines = LineSplitter { if let event = StreamEvent(jsonLine: $0) { out.yield(event) } }
            do {
                try child.start(onOutput: lines.add)
                let exit = await withTaskCancellationHandler {
                    await child.wait()
                } onCancel: {
                    child.closeInput()
                    child.stop(after: .seconds(1))
                }
                if Task.isCancelled { return }
                let reason = String(decoding: exit.stderr, as: UTF8.self)
                if exit.status != 0, Self.saysUnknown(reason) {
                    out.yield(.unsupported)
                    return
                }
                out.yield(.interrupted(reason.isEmpty ? "mcpscope events ended with code \(exit.status)" : reason))
            } catch {
                out.yield(.interrupted(error.localizedDescription))
            }
            if started.duration(to: .now) > .seconds(10) { pause = backoff.first }
            try? await Task.sleep(for: pause)
            pause = min(pause * 2, backoff.longest)
        }
    }

    /// The texts of a CLI that has no `events` command, or not with these flags. A new try cannot help.
    private static func saysUnknown(_ stderr: String) -> Bool {
        ["unknown subcommand", "unknown command", "flag provided but not defined"].contains(where: stderr.contains)
    }
}

/// Puts the lines of a stream back together. Its chunks end anywhere.
private final class LineSplitter: @unchecked Sendable {
    private var rest = Data()
    private let onLine: (Data) -> Void

    init(onLine: @escaping (Data) -> Void) {
        self.onLine = onLine
    }

    // ChildProcess calls this on one serial queue.
    @Sendable func add(_ chunk: Data) {
        rest.append(chunk)
        while let end = rest.firstIndex(of: UInt8(ascii: "\n")) {
            onLine(Data(rest[rest.startIndex..<end]))
            rest = Data(rest[rest.index(after: end)...])
        }
    }
}
