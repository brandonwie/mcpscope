import Foundation
import MCPScopeCore
import MCPScopeUI

/// `FakeBackend` for the state, with own answers for the results that Overview, Health and Backups load.
@MainActor
final class PageBackend: PartialBackend {
    typealias File = (repo: String, agent: String, path: String, status: String, detail: String)

    let state = FakeBackend()
    var checks: [(name: String, status: String, detail: String, message: String, remediation: String)] = []
    var files: [File] = []
    /// Those in which Git sees the access token, such as `web-app/.mcp.json`.
    var exposed: Set<String> = []
    /// Those where MCPScope kept a changed entry so the agent still starts a server that is off.
    var starts: Set<String> = []
    /// What `render` says about the files that it writes and leaves alone.
    var rewrite: [File] = []
    var fileRepairs: [String: (command: String, effect: String)] = [:]
    /// Why `render` breaks off after these files.
    var rewriteProblem: String?
    /// The commands that do not work: `status`, `doctor`, `check` for the look at the config files, `render` and `backups`.
    var broken: Set<String> = []
    /// The one problem that the status names instead of its own.
    var problem: [String: String]?
    var readOnly: Set<String> = []
    var conflicts: [(repo: String, code: String, agent: String, server: String, message: String)] = []
    /// What the user can do about a conflict, for each of these codes.
    var remedies: [String: String] = [:]
    var auditError: String?
    var syncErrors: [String] = []
    var records: [[String: Any]] = []
    /// A backup that nobody can delete. The command deletes the others and ends with an error.
    var stuck: String?
    var undoID: String?
    var restored = ["/tmp/a"]
    var left: [String] = []
    var calls: [String] = []

    private func answer<T: Decodable>(_ json: Any) throws -> T {
        try JSONDecoder().decode(T.self, from: JSONSerialization.data(withJSONObject: json))
    }

    private func run(_ command: String) throws {
        calls.append(command)
        if broken.contains(String(command.prefix { $0 != " " })) {
            throw CLIRunnerError.executionFailed(code: 1, stderr: "mcpscope: permission denied\n")
        }
    }

    nonisolated func events() -> AsyncStream<StreamEvent> { AsyncStream { _ in } }
    func activity() async throws -> [ActivityEvent] { [] }
    func serviceStatus() async throws -> ServiceStatus { try await state.serviceStatus() }
    func installService() async throws -> ServiceStatus { try await state.installService() }
    func cliLinkStatus() async -> CLILinkStatus { await state.cliLinkStatus() }
    func toggle(repo: String, server: String, enabled: Bool, exposure: String?, approveStdio: Bool) async throws -> ToggleResult {
        try await state.toggle(repo: repo, server: server, enabled: enabled, exposure: exposure, approveStdio: approveStdio)
    }

    /// Like the real status, this one only has the problems of servers that agents get from MCPScope.
    func status() async throws -> StatusSnapshot {
        try run("status")
        var status = try await state.status()
        for index in status.repos.indices where readOnly.contains(status.repos[index].slug) { status.repos[index].vendors = [] }
        let used = Set(status.repos.filter { !$0.isReadOnly }.flatMap(\.servers).filter(\.enabled).map(\.name))
        status.attention.removeAll { $0.server.map { !used.contains($0) } ?? false }
        if let problem {
            status.attention = [try answer(["severity": "critical", "title": "x", "detail": "", "command": ""].merging(problem) { $1 })]
        }
        return status
    }

    func doctor() async throws -> DoctorReport {
        try run("doctor")
        return try answer(["ok": true, "checks": checks.map {
            ["name": $0.name, "status": $0.status, "detail": $0.detail, "message": $0.message, "remediation": $0.remediation]
        }] as [String: Any])
    }

    func checkConfigFiles() async throws -> ConfigFilesReport {
        try run("check")
        return try report(files)
    }

    /// Like the real command, this one prints its report also when it leaves a file alone.
    func render(repo: String) async throws -> ConfigFilesReport {
        try run("render \(repo)")
        // A refusal leaves the other files of this repository up to date.
        for i in files.indices where files[i].repo == repo && ["drift", "would_update"].contains(files[i].status) {
            files[i].status = "unchanged"
        }
        let own = rewrite.filter { $0.repo == repo }
        if !own.isEmpty { return try report(own, problem: rewriteProblem) }
        return try report(files.filter { $0.repo == repo && $0.status.hasPrefix("refused") }, problem: rewriteProblem)
    }

    func renderAll() async throws -> ConfigFilesReport {
        files = rewrite.map { file in
            var file = file
            if file.status == "updated" { file.status = "unchanged" }
            return file
        }
        try run("render")
        return try report(rewrite, problem: rewriteProblem)
    }

    func report(_ files: [File], problem: String? = nil) throws -> ConfigFilesReport {
        var report: [String: Any] = ["actions": files.map {
            let path = "\($0.repo)/\($0.path)"
            var row: [String: Any] = ["repo": $0.repo, "vendor": $0.agent, "path": "/tmp/\(path)", "status": $0.status,
                                      "detail": $0.detail, "exposed": exposed.contains(path)]
            if starts.contains(path) && $0.status == "kept" { row["starts"] = true }
            if let repair = fileRepairs[path] {
                row["repair"] = repair.command
                row["effect"] = repair.effect
            }
            return row
        }]
        report["error"] = problem
        return try answer(report)
    }

    func audit(repoPath: String?) async throws -> AuditReport {
        if let auditError { throw CLIRunnerError.executionFailed(code: 1, stderr: auditError) }
        func rows(_ found: [(repo: String, code: String, agent: String, server: String, message: String)]) -> [[String: Any]] {
            found.map { conflict in
                ["severity": "warning", "code": conflict.code, "vendor": conflict.agent, "server": conflict.server, "message": conflict.message,
                 "repo_path": "/tmp/\(conflict.repo)"].merging(remedies[conflict.code].map { ["remediation": $0] } ?? [:]) { $1 }
            }
        }
        return try answer([
            // This list has every conflict, also one of a repository that is not connected any more.
            "timestamp": "", "conflicts": rows(conflicts), "summary": ["global_sources": 0, "repos_audited": 2, "critical_count": 0, "warning_count": 0, "direct_remote_hits": 0],
            "repos": state.on.keys.sorted().map { slug in
                ["repo_path": "/tmp/\(slug)", "slug": slug, "in_manifest": true, "migration_state": "proxied", "can_adopt_safe": true,
                 "requires_takeover": false, "recommended_action": "verify", "explanation": "", "plan_sha256": "",
                 "conflicts": rows(conflicts.filter { $0.repo == slug })] as [String: Any]
            },
        ] as [String: Any])
    }

    func syncBroker() async throws -> SyncResult {
        try run("sync")
        return try answer(["created": [], "skipped": ["notion"], "errors": syncErrors] as [String: Any])
    }

    func version() async throws -> VersionInfo {
        try answer(["cli_version": "0.4.0", "cli_commit": "abc", "cli_path": "/tmp/mcpscope", "daemon_outdated": false, "app_outdated": false] as [String: Any])
    }

    func backups() async throws -> [BackupRecord] {
        try run("backups")
        return try answer(records)
    }

    func deleteBackups(ids: [String], accepting: [String: [String]]) async throws -> DeleteBackupsResult {
        try run("delete \(ids.joined(separator: " "))" + (accepting.isEmpty ? " --confirm delete" : " --confirm lost"))
        if records.contains(where: { record in
            guard let id = record["id"] as? String, ids.contains(id) else { return false }
            return (record["only_copy_of"] as? [String] ?? []) != (accepting[id] ?? [])
        }) {
            throw CLIRunnerError.executionFailed(code: 1, stderr: "To delete it for good, add: --confirm lost")
        }
        records.removeAll { record in ids.contains { $0 == record["id"] as? String && $0 != stuck } }
        if ids.contains(where: { $0 == stuck }) { throw CLIRunnerError.executionFailed(code: 1, stderr: "mcpscope: permission denied\n") }
        return try answer(["deleted": ids])
    }

    func restore(backupID: String) async throws -> RestoreResult {
        try run("restore \(backupID)")
        return try answer(["backup_id": backupID, "restored_items": restored, "removed_paths": [], "skipped": left, "undo_backup_id": undoID ?? ""] as [String: Any])
    }
}

extension MCPScopeSmoke {
    static func value<T>(of optional: T?, file: StaticString = #fileID, line: UInt = #line) throws -> T {
        guard let optional else { throw Failure(description: "\(file):\(line): expected a value") }
        return optional
    }

    @MainActor
    static func makePageStore(_ cli: PageBackend, daemon: FakeDaemon? = nil) async -> AppStore {
        let store = AppStore(backend: cli, daemon: daemon, preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        return store
    }
}
