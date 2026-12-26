import Foundation
import MCPScopeCore

// The report of `mcpscope verify` in the words of the app, for every page that shows a test.
extension VerifyReport {
    /// Such as "14 tools, 212 ms". Nil when the test failed.
    public var success: String? {
        guard ok, let probe = liveProbe else { return ok ? "Works" : nil }
        return "\(probe.upstreamToolCount) \(probe.upstreamToolCount == 1 ? "tool" : "tools"), \(RequestWords.duration(Int64(probe.latencyMS)))"
    }

    /// Why the test failed. Agents with the same problem are in one line, because one click repairs all of them.
    public var problems: [TestProblem] {
        guard !ok else { return [] }
        let found = failures.compactMap { problem($0, among: failures) }.unique
        return found.isEmpty ? [TestProblem("The test failed.", .tryAgain)] : found
    }

    /// Good to know, although the server works.
    public var notes: [String] {
        ((killTest?.passed == true ? ["The pause of \(server) works too."] : [])
            + warnings.compactMap { problem($0, among: warnings)?.text }).unique
    }

    private func problem(_ text: String, among texts: [String]) -> TestProblem? {
        if let conflict = conflicts?.first(where: { $0.message == text }) { return words(for: conflict, among: texts) }
        guard text.prefixMatch(of: #/\w+ config check failed:/#) != nil else { return words(for: text) }
        // An entry that leads somewhere else has a line of its own, with the button that helps there.
        let explained = conflicts(["direct_url_bypassing_broker", "wrong_broker_endpoint"], among: texts).map(\.vendor)
        let agents = texts.compactMap { $0.prefixMatch(of: #/(\w+) config check failed:/#).map { String($0.1) } }
            .filter { !explained.contains($0) }
        return agents.isEmpty ? nil : TestProblem("The \(names(agents)) settings here do not point to MCPScope.", .rewriteFiles)
    }

    /// The code of a conflict chooses the words and the button, because its message can change with every version.
    private func words(for conflict: ShadowConflict, among texts: [String]) -> TestProblem? {
        let agents = conflicts([conflict.code], among: texts).map(\.vendor).unique
        switch conflict.code {
        case "direct_url_bypassing_broker":
            return .init("\(names(agents)) \(agents.count == 1 ? "reaches" : "reach") \(server) directly here, not through MCPScope.", .review)
        case "wrong_broker_endpoint":
            return .init("The entry for \(server) in the \(names(agents)) settings here belongs to another repository or server.", .rewriteFiles)
        case "global_direct_shadows_or_duplicates":
            return .init("\(server) is also set up outside MCPScope, in the global settings of \(names(agents)).", .review)
        case "claude_project_entry_shadows":
            return .init("Claude Code has its own entry for \(server) in this folder, and it can win over this one.", .review)
        // The status has a row about this, with a button, and unlike a test it is always up to date. Health names a worktree
        // that Codex alone does not trust.
        case "codex_missing_trust_row":
            return nil
        case "off_in_codex":
            return .init("The settings of Codex turn \(server) off, so Codex leaves it out here.", .rewriteFiles)
        default:
            if conflict.remediation?.contains("mcpscope adopt ") == true { return .init(conflict.message, .review) }
            return .init(conflict.advice(for: conflict.message), .tryAgain)
        }
    }

    /// The conflicts of these kinds whose messages are among the texts.
    private func conflicts(_ codes: Set<String>, among texts: [String]) -> [ShadowConflict] {
        (conflicts ?? []).filter { codes.contains($0.code) && texts.contains($0.message) }
    }

    private func names(_ agents: [String]) -> String { agents.map(Agent.name).unique.inWords }

    /// The test itself speaks to people who know how MCPScope works inside.
    private func words(for text: String) -> TestProblem {
        // First, because the answer of a server can hold any other text.
        if let answer = text.prefixMatch(of: #/loopback MCP probe failed:\s*/#) { return words(forRequest: String(text[answer.range.upperBound...])) }
        if let killTest, killTest.detail == text {
            guard killTest.restoredEnabled else { return .init("\(server) is still paused after the test.", .resume) }
            return .init("The pause test of \(server) failed: \(text)", .tryAgain)
        }
        if text.hasPrefix("daemon unreachable") { return .init("The service is not running.", .startService) }
        if text.hasPrefix("read local token") { return .init("MCPScope cannot read its local key.", .restartService) }
        if text.hasPrefix("server ") {
            if text.contains("is not registered in daemon") { return .init("The service does not know \(server) yet.", .restartService) }
            if text.contains("kill switch ON") { return .init("\(server) is paused everywhere.", .resume) }
            if text.contains("requires sign-in") { return .init("\(server) needs a sign-in.", .signIn) }
            if text.contains("missing a vaulted header secret") { return .init("\(server) needs a key.", .enterKey) }
        }
        if text.hasPrefix("loopback endpoint returned 0 upstream tools") { return .init("\(server) has no tools.", .tryAgain) }
        if text.hasPrefix("mcpscope_list does not include") { return .init("The gateway does not offer \(server) here.", .tryAgain) }
        if text.hasPrefix("loopback endpoint missing X-MCPScope-Instance") || text.hasPrefix("unexpected MCP serverInfo.name") {
            return .init("Another program answers on MCPScope’s port.", .tryAgain)
        }
        if let agent = text.prefixMatch(of: #/(\w+) uses a legacy unscoped broker endpoint/#) {
            return .init("The settings of \(Agent.name(of: String(agent.1))) here are from an older version of MCPScope.", .rewriteFiles)
        }
        return .init(text, .tryAgain)
    }

    /// Why the service could not answer the request of the test. It says itself what has happened and what helps, for agents and
    /// for people: "MCPScope: linear is signed out. Open MCPScope and choose Sign In for linear, or run: mcpscope login linear".
    /// The user is in the app already, so here a button says the second part.
    private func words(forRequest error: String) -> TestProblem {
        let mark = "MCPScope: ", advice = ". Open MCPScope and "
        if error == "the server has more than 100 pages of tools" { return .init("\(server) has more than 100 pages of tools.", .tryAgain) }
        guard error.hasPrefix(mark) else {
            let isLate = error.contains("context deadline exceeded") // The test itself ends after fifteen seconds.
            return .init(isLate ? "\(server) did not answer in time. Try again later, or check your network." : "\(server) did not answer: \(error)", .tryAgain)
        }
        let words = String(error.dropFirst(mark.count))
        if let start = words.range(of: advice, options: .backwards) {
            let buttons: [(String, TestProblem.Repair)] = [("choose Sign In", .signIn), ("choose Enter Key", .enterKey), ("choose Resume", .resume)]
            let button = buttons.first { words[start.upperBound...].hasPrefix($0.0) }
            return .init(words[..<start.lowerBound] + ".", button?.1 ?? .tryAgain)
        }
        let restart = " with: mcpscope service restart"
        if words.hasSuffix(restart) { return .init(words.dropLast(restart.count) + ".", .restartService) }
        // The page of the server shows its address.
        return .init(words.replacing(" with: mcpscope status", with: "") + ".", .tryAgain)
    }
}

extension Sequence where Element: Hashable {
    /// Each element once, at its first place.
    var unique: [Element] {
        var seen: Set<Element> = []
        return filter { seen.insert($0).inserted }
    }
}
