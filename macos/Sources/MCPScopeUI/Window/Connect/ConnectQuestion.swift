import Foundation
import MCPScopeCore

/// The question before MCPScope connects a repo and changes something outside of it.
public struct ConnectQuestion: Equatable, Sendable {
    public let title: String
    public let message: String
    public let button: String
    public let isDestructive: Bool

    public init(about risks: [AdoptRisk], in repo: FoundRepo) {
        let name = repo.connectedSlug ?? repo.name, codes = risks.map(\.code)
        switch codes {
        case ["untrack"]: (title, button) = ("Make \(name) read only?", "Make Read Only")
        case ["prune"]: (title, button) = ("Also remove the global copies?", "Connect and Remove")
        default: (title, button) = ("Continue with \(name)?", "Continue")
        }
        isDestructive = codes.contains("prune")
        message = risks.map { risk in
            switch risk.code {
            case "untrack":
                return "MCPScope will only read \(name) from now on. It stops updating the config files there. The files stay "
                    + "and can go out of date."
            case "prune": return Self.removal(of: repo.removableEntries)
            default: return risk.message
            }
        }.joined(separator: "\n\n")
    }

    private static func removal(of entries: [ShadowConflict]) -> String {
        let servers = Set(entries.compactMap { $0.matchedServer ?? $0.server }).sorted()
        let files = Set(entries.filter { $0.code != "claude_project_entry_shadows" }.compactMap(\.globalConfigPath)).sorted()
        var places = files.map { ($0 as NSString).abbreviatingWithTildeInPath }
        if entries.contains(where: { $0.code == "claude_project_entry_shadows" }) { places.append("Claude Code's own entry for this folder") }
        return "This removes \(servers.inWords) from \(places.inWords). Every repository that MCPScope does not manage loses "
            + "\(servers.count == 1 ? "it" : "them") too."
    }
}

extension [String] {
    /// "notion, linear and sentry". English in every region, like the text around it.
    var inWords: String {
        count < 2 ? joined() : dropLast().joined(separator: ", ") + " and " + self[count - 1]
    }
}
