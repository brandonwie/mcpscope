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
            // The command line tool names each server and each file that it changes. Nothing here can know that better.
            risk.code != "untrack" ? risk.message : "MCPScope will only read \(name) from now on. It stops updating the config files there. "
                + "The files stay and can go out of date."
        }.joined(separator: "\n\n")
    }
}

extension [String] {
    /// "notion, linear and sentry". English in every region, like the text around it.
    var inWords: String {
        count < 2 ? joined() : dropLast().joined(separator: ", ") + " and " + self[count - 1]
    }
}
