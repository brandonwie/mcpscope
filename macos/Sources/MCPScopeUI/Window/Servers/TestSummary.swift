import Foundation
import MCPScopeCore

/// A connection test in words for people.
public struct TestSummary: Equatable, Sendable {
    /// Something that is wrong, and what helps against it.
    public struct Reason: Hashable, Identifiable, Sendable {
        public var id: String { text }
        public let text: String
        public let remedy: Remedy
    }

    public enum Remedy: Sendable {
        case rewriteFiles, startService, restartService, resume, signIn, enterKey, openRepository, testAgain
    }

    /// Such as "Works: 19 tools in 212 ms." Nil when the test failed.
    public let success: String?
    /// All of them, because the first one is not always the cause.
    public internal(set) var reasons: [Reason]
    /// The words of the test itself, for Copy.
    public let source: String
    /// When the test ended.
    public internal(set) var time: Date?

    public var works: Bool { success != nil }

    public init(_ report: VerifyReport) {
        source = report.failures.joined(separator: "\n")
        guard !report.ok else {
            let tools = report.liveProbe.map { "Works: \($0.upstreamToolCount) \($0.upstreamToolCount == 1 ? "tool" : "tools") in \($0.latencyMS) ms." }
            (success, reasons) = ((tools ?? "Works.") + (report.killTest?.passed == true ? " The pause works too." : ""), [])
            return
        }
        // One click repairs the files of all agents, so they are in one sentence.
        let agents = report.failures.compactMap { $0.prefixMatch(of: #/(\S+) config check failed:/#).map { Agent.name(of: String($0.1)) } }
        var found = agents.isEmpty ? [] : [Reason(text: "The \(agents.formatted()) settings here do not point to MCPScope.", remedy: .rewriteFiles)]
        for failure in report.failures where !failure.contains(" config check failed:") {
            let reason = Self.reason(for: failure, in: report)
            if !found.contains(where: { $0.text == reason.text }) { found.append(reason) }
        }
        (success, reasons) = (nil, found.isEmpty ? [Reason(text: "The test failed.", remedy: .testAgain)] : found)
    }

    /// A test that could not run at all.
    init(error: String) {
        (success, reasons, source) = (nil, [Reason(text: error, remedy: .testAgain)], error)
    }

    /// The test speaks to people who know how MCPScope works inside. An unknown text stays as it is.
    private static func reason(for failure: String, in report: VerifyReport) -> Reason {
        let server = report.server
        if let pause = report.killTest, pause.detail == failure {
            return pause.restoredEnabled ? Reason(text: "The pause test of \(server) failed: \(failure)", remedy: .testAgain)
                : Reason(text: "\(server) is still paused after the test.", remedy: .resume)
        }
        // Before the others, because the answer of a server can hold any other text.
        let probe = "loopback MCP probe failed:"
        if failure.hasPrefix(probe) {
            return Reason(text: "\(server) did not answer: \(failure.dropFirst(probe.count).trimmingPrefix(while: \.isWhitespace))", remedy: .testAgain)
        }
        let known: [(sign: String, text: String?, remedy: Remedy)] = [
            ("daemon unreachable", "The service is not running.", .startService),
            ("is not registered in daemon", "The service does not know \(server) yet.", .restartService),
            ("is currently disabled", "\(server) is paused everywhere.", .resume),
            ("requires sign-in", "\(server) needs a sign-in.", .signIn),
            ("is missing a vaulted header secret", "\(server) needs a key.", .enterKey),
            ("returned 0 upstream tools", "\(server) offers no tools here.", .testAgain),
            ("mcpscope_list does not include", "The gateway does not offer \(server) here.", .testAgain),
            ("missing X-MCPScope-Instance", "Another program answers at the address of MCPScope.", .testAgain),
            ("unexpected MCP serverInfo.name", "Another program answers at the address of MCPScope.", .testAgain),
            // These texts are for people already, and they name the file.
            ("belongs to another repository or server", nil, .rewriteFiles),
            ("not through MCPScope", nil, .openRepository),
            ("in the global settings of", nil, .openRepository),
        ]
        guard let match = known.first(where: { failure.contains($0.sign) }) else { return Reason(text: failure, remedy: .testAgain) }
        return Reason(text: match.text ?? failure, remedy: match.remedy)
    }
}
