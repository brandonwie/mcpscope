import Foundation

/// A child process whose output is read while it runs.
///
/// Both pipes are drained at the same time. A process that fills the pipe nobody
/// reads stops and waits, and a reader that waits for it to end never comes back.
final class ChildProcess: @unchecked Sendable {
    struct Exit: Sendable {
        let status: Int32
        let stdout: Data
        let stderr: Data
        let timedOut: Bool
    }

    // Everything below is touched on this queue only.
    private let queue = DispatchQueue(label: "dev.brandonwie.mcpscope.child", qos: .userInitiated)
    private let running = DispatchGroup()
    private let process = Process()
    private let input: Pipe?
    private let text: Data?
    private var channels: [DispatchIO] = []
    private var stdout = Data()
    private var stderr = Data()
    private var timedOut = false

    /// - Parameters:
    ///   - text: what the child reads from its stdin, at most a few kilobytes.
    ///   - holdsInputOpen: keeps the child's stdin open until `closeInput()`
    ///     or until this app ends, also by a crash. Without both the child reads nothing.
    init(_ executable: URL, _ arguments: [String], environment: [String: String]? = nil, text: Data? = nil,
         holdsInputOpen: Bool = false) {
        self.text = text
        input = holdsInputOpen || text != nil ? Pipe() : nil
        process.executableURL = executable
        process.arguments = arguments
        // An explicit nil starts the child with an empty environment, not with the one of this process.
        if let environment { process.environment = environment }
        process.standardInput = input ?? FileHandle.nullDevice
    }

    /// Starts the process. `onOutput` receives stdout as it arrives, on a private queue;
    /// without it, stdout is collected for `wait()`.
    func start(onOutput: (@Sendable (Data) -> Void)? = nil) throws {
        try queue.sync {
            let out = Pipe(), err = Pipe()
            process.standardOutput = out
            process.standardError = err
            process.terminationHandler = { [self] _ in queue.async { self.ended() } }
            do {
                try process.run()
            } catch {
                process.terminationHandler = nil
                throw error
            }
            if let text, let writer = input?.fileHandleForWriting {
                // A child that ended early must not end this app with SIGPIPE.
                _ = fcntl(writer.fileDescriptor, F_SETNOSIGPIPE, 1)
                try? writer.write(contentsOf: text)
                try? writer.close()
            }
            running.enter()
            drain(out.fileHandleForReading) { [self] chunk in
                if let onOutput { onOutput(chunk) } else { stdout.append(chunk) }
            }
            drain(err.fileHandleForReading) { [self] chunk in
                stderr.append(chunk)
                // The reason for a failure is at the end.
                if stderr.count > 1 << 20 { stderr = stderr.suffix(1 << 16) }
            }
        }
    }

    /// Returns when the process has ended and its output is read.
    func wait() async -> Exit {
        await withCheckedContinuation { continuation in
            running.notify(queue: queue) { [self] in
                continuation.resume(returning: Exit(
                    status: process.terminationStatus, stdout: stdout, stderr: stderr, timedOut: timedOut
                ))
            }
        }
    }

    /// Ends the process after `delay`: SIGTERM, then SIGKILL if it is still there after `grace`.
    func stop(after delay: Duration = .zero, isTimeout: Bool = false, grace: Duration = .seconds(2)) {
        queue.asyncAfter(deadline: .now() + delay.seconds) { [weak self] in
            guard let self, self.process.isRunning else { return }
            self.timedOut = self.timedOut || isTimeout
            self.process.terminate()
            self.queue.asyncAfter(deadline: .now() + grace.seconds) { [weak self] in
                guard let self, self.process.isRunning else { return }
                kill(self.process.processIdentifier, SIGKILL)
            }
        }
    }

    func closeInput() {
        queue.async { [self] in try? input?.fileHandleForWriting.close() }
    }

    private func drain(_ handle: FileHandle, to consume: @escaping (Data) -> Void) {
        running.enter()
        let channel = DispatchIO(type: .stream, fileDescriptor: handle.fileDescriptor, queue: queue) { _ in
            try? handle.close()
        }
        channel.setLimit(lowWater: 1)
        channel.read(offset: 0, length: .max, queue: queue) { [running] done, data, _ in
            if let data, !data.isEmpty { consume(Data(data)) }
            guard done else { return }
            channel.close()
            running.leave()
        }
        channels.append(channel)
    }

    private func ended() {
        process.terminationHandler = nil
        running.leave()
        // A process that this one started can still hold the pipes. Do not wait for it.
        queue.asyncAfter(deadline: .now() + 2) { [self] in
            channels.forEach { $0.close(flags: .stop) }
            channels = []
        }
    }
}

extension Duration {
    var seconds: TimeInterval {
        TimeInterval(components.seconds) + TimeInterval(components.attoseconds) / 1e18
    }
}
