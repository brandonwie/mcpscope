import Foundation

/// The agents have short IDs in the manifest and in the JSON of the CLI, there named "vendors".
public enum Agent {
    /// The agents that MCPScope writes config files for, in the order in which people see them.
    public static let connectable = ["claude", "codex", "agy", "opencode"]

    /// The name for people.
    public static func name(of vendor: String) -> String {
        switch vendor {
        case "claude": return "Claude Code"
        case "claude_desktop": return "Claude Desktop"
        case "codex": return "Codex"
        case "agy": return "Antigravity"
        case "opencode": return "OpenCode"
        case "cursor": return "Cursor"
        case "vscode": return "VS Code"
        // A folder that belongs to no agent alone.
        case "all": return "All agents"
        // One that only a newer CLI knows.
        default: return vendor.replacing("_", with: " ").capitalized
        }
    }
}

extension RepoRow {
    /// The names of the agents that get the servers of this repo. Empty for a read-only repo.
    public var agents: [String] { vendors.map(Agent.name(of:)) }
}

extension OnboardCandidate {
    /// The names of the agents that have this server in their global config.
    public var agents: [String] { Set(sources.map { Agent.name(of: $0.vendor) }).sorted() }
}
