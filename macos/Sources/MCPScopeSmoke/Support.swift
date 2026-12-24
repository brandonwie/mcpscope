import Foundation

struct Failure: Error, CustomStringConvertible {
    let description: String
}

/// Something has happened. `withObservationTracking` may report it from any thread.
final class Flag: @unchecked Sendable {
    private let lock = NSLock()
    private var value = false
    var isSet: Bool { lock.withLock { value } }
    func set() { lock.withLock { value = true } }
}

extension MCPScopeSmoke {
    static func expect(_ isTrue: Bool, _ what: String, file: StaticString = #fileID, line: UInt = #line) throws {
        guard isTrue else { throw Failure(description: "\(file):\(line): expected: \(what)") }
    }

    /// Waits for something that happens in the background.
    @MainActor
    static func eventually(_ what: String, file: StaticString = #fileID, line: UInt = #line, _ isTrue: () -> Bool) async throws {
        let end = ContinuousClock.now + .seconds(10)
        while !isTrue() {
            try expect(ContinuousClock.now < end, "\(what), within ten seconds", file: file, line: line)
            try await Task.sleep(for: .milliseconds(5))
        }
    }

    static func decode<T: Decodable>(_ json: String) throws -> T {
        try JSONDecoder().decode(T.self, from: Data(json.utf8))
    }

    /// Makes a folder for the time of `work`. Its path is short, because a Unix socket below it may
    /// have at most 104 characters.
    static func withFolder<T>(_ work: (URL) async throws -> T) async throws -> T {
        let folder = FileManager.default.temporaryDirectory.appendingPathComponent("ms-\(UUID().uuidString.prefix(8))")
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: folder) }
        return try await work(folder)
    }

    /// Writes a small shell script that stands in for the CLI.
    static func script(_ body: String, in folder: URL) throws -> URL {
        let file = folder.appendingPathComponent("cli-\(UUID().uuidString.prefix(8))")
        try "#!/bin/sh\n\(body)\n".write(to: file, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: file.path)
        return file
    }
}
