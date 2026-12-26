import Foundation

/// One thing that needs the user, as `mcpscope status --json` reports it.
public struct AttentionItem: Codable, Equatable, Identifiable, Sendable {
    public enum Severity: String, Codable, Sendable {
        case critical, warning, info
    }

    /// What repairs the problem.
    public enum Action: String, Codable, Sendable {
        case startService = "start_service"
        case restartService = "restart_service"
        case signIn = "sign_in"
        case resume
        case setHeader = "set_header"
        case removeRepo = "remove_repo"
        case moveData = "move_data"
    }

    public var id: String { [code, server ?? "", repo ?? ""].joined(separator: ":") }
    /// Stable name of the problem, for example `sign_in_required`. Show `title` to people.
    public let code: String
    public let severity: Severity
    public let title: String
    public let detail: String
    public let server: String?
    public let repo: String?
    /// Where a problem of `server` is. Nil when that is each repository in which agents use the server.
    public let repos: [String]?
    /// Nil when no single command repairs it, or when a newer CLI names an action this app does not know.
    public let action: Action?
    /// The CLI command that does the same as `action`.
    public let command: String
    /// Consequences or follow-up steps to show beside the command.
    public let effect: String?

    /// Agents cannot use a server, because the user wants it so.
    public var isPause: Bool { code == "server_paused" }
    /// Nothing is wrong. It is only good to know, such as one call that a server refused.
    public var isNotice: Bool { severity == .info && !isPause }
    /// Something about a server or a repository beside its own state, such as a second server of the same name in T3 Code.
    /// As far as MCPScope knows, agents can use the server. So it can stand beside a row about that state. A newer CLI has
    /// more of these than this app knows.
    public var isRemark: Bool {
        guard action == nil, (server ?? repo) != nil else { return false }
        return !["server_paused", "sign_in_required", "header_missing", "server_error", "repo_missing", "files_not_written", "files_old", "file_changed", "server_still_starts"].contains(code)
    }
    /// Agents cannot use this server, and the user did not ask for that.
    public func isTrouble(of server: String) -> Bool { self.server == server && severity != .info && !isRemark }

    enum CodingKeys: String, CodingKey {
        case code, severity, title, detail, server, repo, repos, action, command, effect
    }

    public init(code: String, severity: Severity, title: String, detail: String, server: String? = nil, repo: String? = nil,
                repos: [String]? = nil, action: Action? = nil, command: String, effect: String? = nil) {
        self.code = code
        self.severity = severity
        self.title = title
        self.detail = detail
        self.server = server
        self.repo = repo
        self.repos = repos
        self.action = action
        self.command = command
        self.effect = effect
    }

    // A value from a newer CLI must not hide the rest of the status.
    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        func text(_ key: CodingKeys) throws -> String? {
            try c.decodeIfPresent(String.self, forKey: key).flatMap { $0.isEmpty ? nil : $0 }
        }
        code = try c.decode(String.self, forKey: .code)
        severity = try text(.severity).flatMap(Severity.init) ?? .warning
        title = try text(.title) ?? code
        detail = try text(.detail) ?? ""
        server = try text(.server)
        repo = try text(.repo)
        repos = try c.decodeIfPresent([String].self, forKey: .repos)
        action = try text(.action).flatMap(Action.init)
        command = try text(.command) ?? ""
        effect = try text(.effect)
    }
}
