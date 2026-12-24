import Foundation
import MCPScopeCore

/// What stands in the row of a server after a connection test.
public struct TestResult: Equatable, Sendable {
    /// Such as "14 tools, 212 ms". Nil when the test failed, and while the first one runs.
    public let success: String?
    /// Why the test failed. All reasons, because the first one is not always the cause.
    public let problems: [TestProblem]
    /// Good to know, although it changes nothing now.
    public let notes: [String]
    /// The next test runs. Until it ends, the row shows this result.
    public let isRunning: Bool
    public let date: Date?
}

/// A reason why a connection test failed, and what to do about it.
public struct TestProblem: Hashable, Identifiable, Sendable {
    public enum Repair: Sendable {
        case rewriteFiles, startService, restartService, resume, signIn, enterKey, review, tryAgain

        public var title: String {
            switch self {
            case .rewriteFiles: return "Rewrite Config Files"
            case .startService: return "Start"
            case .restartService: return "Restart Service"
            case .resume: return "Resume"
            case .signIn: return "Sign In"
            case .enterKey: return "Enter Key…"
            case .review: return "Review…"
            case .tryAgain: return "Try Again"
            }
        }
    }

    public var id: String { text }
    public let text: String
    public let repair: Repair

    init(_ text: String, _ repair: Repair) {
        self.text = text
        self.repair = repair
    }
}

extension TestResult {
    /// Nil before the first test.
    init?(_ test: Loadable<VerifyReport>) {
        guard test.isLoading || test.value != nil || test.error != nil else { return nil }
        isRunning = test.isLoading
        date = test.loadedAt
        // After an error the value is from a test before it.
        let report = test.error == nil ? test.value : nil
        success = report?.success
        problems = report?.problems ?? test.error.map { [TestProblem($0, .tryAgain)] } ?? []
        notes = report?.notes ?? []
    }
}

// MARK: - The words of the CLI in the words of the app

extension VerifyReport {
    public var success: String? {
        guard ok, let probe = liveProbe else { return ok ? "Works" : nil }
        let time = probe.latencyMS < 1000 ? "\(probe.latencyMS) ms"
            : "\((Double(probe.latencyMS) / 1000).formatted(.number.precision(.fractionLength(1)))) s"
        return "\(probe.upstreamToolCount) \(probe.upstreamToolCount == 1 ? "tool" : "tools"), \(time)"
    }

    /// Two agents with the same problem are one problem, because one click repairs both.
    public var problems: [TestProblem] {
        guard !ok else { return [] }
        let agents = failures.compactMap { $0.prefixMatch(of: #/(\w+) config check failed:/#) }.map { Agent.name(of: String($0.1)) }
        var found = agents.isEmpty ? []
            : [TestProblem("The \(agents.formatted()) settings here do not point to MCPScope.", .rewriteFiles)]
        for failure in failures where failure.prefixMatch(of: #/\w+ config check failed:/#) == nil {
            let problem = problem(failure)
            if !found.contains(problem) { found.append(problem) }
        }
        return found.isEmpty ? [TestProblem("The test failed.", .tryAgain)] : found
    }

    public var notes: [String] {
        (killTest?.passed == true ? ["The pause works too."] : []) + warnings.map { warning in
            if warning.hasPrefix("Codex global config lacks trust_level") {
                return "Codex does not trust this folder yet, so it ignores the settings here. Open the folder in Codex once and accept."
            }
            if warning.hasPrefix("Claude project override for") {
                return "Claude Code has an own entry for \(server) in your global settings, and it can win over this one."
            }
            if let agent = warning.prefixMatch(of: #/(\w+) uses a legacy unscoped broker endpoint/#) {
                return "The settings of \(Agent.name(of: String(agent.1))) here are from an older version of MCPScope."
            }
            return problem(warning).text
        }
    }

    private func problem(_ failure: String) -> TestProblem {
        // First, because the answer of a server can hold any other text.
        if let answer = failure.prefixMatch(of: #/loopback MCP probe failed:\s*/#) {
            return .init("\(server) did not answer: \(failure[answer.range.upperBound...])", .tryAgain)
        }
        if failure.hasPrefix("daemon unreachable") { return .init("The service is not running.", .startService) }
        if failure.hasPrefix("server ") {
            if failure.contains("is not registered in daemon") { return .init("The service does not know \(server) yet.", .restartService) }
            if failure.contains("kill switch ON") { return .init("\(server) is paused everywhere.", .resume) }
            if failure.contains("requires sign-in") { return .init("\(server) needs a sign-in.", .signIn) }
            if failure.contains("missing a vaulted header secret") { return .init("\(server) needs a key.", .enterKey) }
        }
        if failure.hasPrefix("loopback endpoint returned 0 upstream tools") {
            return .init("\(server) offers no tools. Is it on in this repository?", .tryAgain)
        }
        if failure.hasPrefix("mcpscope_list does not include") { return .init("The gateway does not offer \(server) here.", .tryAgain) }
        if failure.hasPrefix("loopback endpoint missing X-MCPScope-Instance") || failure.hasPrefix("unexpected MCP serverInfo.name") {
            return .init("Another program answers on MCPScope's port.", .tryAgain)
        }
        if let agent = failure.prefixMatch(of: #/Global (\w+) server /#) {
            return .init("\(server) is also set up outside MCPScope, in the global settings of \(Agent.name(of: String(agent.1))).", .review)
        }
        if let agent = failure.firstMatch(of: #/ \((\w+)\) still points directly to /#) {
            return .init("\(server) is also set up outside MCPScope, in the \(Agent.name(of: String(agent.1))) settings here.", .review)
        }
        if failure.contains("uses the wrong repo or broker ID") || failure.contains("stdio-shim targets wrong repo or server") {
            return .init("A config file here points to another repository.", .rewriteFiles)
        }
        if failure.contains("failed to re-enable") { return .init("\(server) is still paused after the test.", .resume) }
        if failure.contains("falsification mismatch") { return .init("The pause of \(server) did not work in the test.", .tryAgain) }
        return .init(failure, .tryAgain)
    }
}
