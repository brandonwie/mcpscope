import Foundation

/// The preview or result of turning a server on or off globally (`mcpscope on|off <name> --global --json`).
public struct GlobalServerResult: Codable, Equatable, Sendable {
    public let server: String
    public let enabled: Bool
    public let dryRun: Bool
    public let agents: [String]
    public let files: [GlobalFileChange]
    /// Repository slugs where the server remains on via project settings after turning Global off.
    public let projectOn: [String]
    public let projectOff: [String]
    public let projectUnlisted: [String]
    /// Files or entries blocking the change. Do not apply while non-empty.
    public let blocked: [GlobalBlocker]
    public let planSHA256: String
    /// Includes entry identities, independent of whether replacement has been approved.
    public let reviewSHA256: String?
    public let backupID: String?
    public let notes: [String]

    /// True when one or more files or personal entries prevent applying this plan.
    public var isBlocked: Bool { !blocked.isEmpty }
    /// Blockers that represent eligible personal entries which `--replace` can overwrite with explicit consent.
    public var replaceableBlockers: [GlobalBlocker] { blocked.filter(\.canReplace) }
    /// Blockers that cannot be cleared with `--replace` and require manual resolution first.
    public var hardBlockers: [GlobalBlocker] { blocked.filter { !$0.canReplace } }
    /// True when every blocker can be cleared by explicitly approving `--replace`.
    public var canUnblockWithReplace: Bool { !blocked.isEmpty && hardBlockers.isEmpty }

    enum CodingKeys: String, CodingKey {
        case server, enabled, agents, files, blocked, notes
        case dryRun = "dry_run"
        case projectOn = "project_on"
        case projectOff = "project_off"
        case projectUnlisted = "project_unlisted"
        case planSHA256 = "plan_sha256"
        case reviewSHA256 = "review_sha256"
        case backupID = "backup_id"
    }
}

/// One config file change planned or applied for a global server switch.
public struct GlobalFileChange: Codable, Equatable, Identifiable, Sendable {
    public enum Action: String, Codable, Equatable, Sendable {
        case add, replace, remove, restore, update, unchanged
    }

    public var id: String { [agent, path, action, repo ?? ""].joined(separator: ":") }
    public let agent: String
    public let path: String
    public let action: String
    public let repo: String?

    public var kind: Action? { Action(rawValue: action) }
    public var isRepoFile: Bool { repo?.isEmpty == false }
    public var isUnchanged: Bool { action == Action.unchanged.rawValue }
}

/// A file or personal entry preventing a global server change.
public struct GlobalBlocker: Codable, Equatable, Identifiable, Sendable {
    public var id: String { [agent, path, reason].joined(separator: ":") }
    public let agent: String
    public let path: String
    public let reason: String
    public let replace: Bool?

    /// True when this blocker is an eligible personal entry that `--replace` may overwrite with explicit user consent.
    public var canReplace: Bool { replace == true }
}

extension CLIRunner {
    /// Previews or applies a global server switch (`mcpscope on|off <name> --global --json`).
    public func setGlobal(
        server: String,
        enabled: Bool,
        agents: [String] = [],
        replace: Bool = false,
        planSHA: String? = nil,
        dryRun: Bool = false
    ) async throws -> GlobalServerResult {
        var args = [enabled ? "on" : "off", "--global", "--json"] + manifestArgs()
        if dryRun {
            args.append("--dry-run")
        }
        if enabled, !agents.isEmpty {
            args += ["--vendors", agents.joined(separator: ",")]
        }
        if enabled, replace {
            args.append("--replace")
        }
        if !dryRun, let sha = planSHA, !sha.isEmpty {
            args += ["--plan-sha", sha]
        }
        args += ["--", server]
        // Dry runs only read and should cancel promptly; applies run to completion so files are not left half-written.
        let data = dryRun ? try await runRaw(args, timeout: Self.longLimit) : try await change(args)
        return try decode(data)
    }
}
