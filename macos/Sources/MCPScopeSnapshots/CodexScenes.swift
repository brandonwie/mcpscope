import Foundation
import MCPScopeCore
import MCPScopeUI

/// Codex ignores the settings of one repository: the question, what the click does, and the end of the Connect page.
@MainActor
extension Scene {
    static let codex: [Scene] = [
        page("overview-codex-question", .overview, { CodexSample("web-app") }) { ask($0) },
        page("repository-codex-refused", .repos("web-app"), { CodexSample("web-app", trust: "refused") }) { ask($0) },
        page("repository-codex-trusted", .repos("web-app"), { CodexSample("web-app") }) { await letCodexUse($0) },
        page("health-codex-failed", .health, { CodexSample("web-app", command: .fails) }) { await letCodexUse($0) },
        Scene(name: "panel-codex-failed", surface: .panel, mood: .fine, prepare: { await letCodexUse($0) },
              sample: { _ in CodexSample("web-app", command: .fails) }),
        page("connect-codex", .connect, { CodexSample("admin-panel") }, prepare: { await scan("admin-panel", in: $0) }) { await connect(in: $0) },
        page("connect-codex-list", .connect, { CodexSample("admin-panel") }, prepare: { await scan("", in: $0) }) { await connect(in: $0) },
        page("connect-codex-changing", .connect, { CodexSample("admin-panel", command: .hangs) }, prepare: { await scan("admin-panel", in: $0) }) {
            await connect(in: $0)
            await letCodexUse($0)
        },
        Scene(name: "window-backups-codex", surface: .window(.backups("trust")), mood: .fine, prepare: { await $0.loadBackups().value },
              sample: { _ in changes() }),
    ]

    /// `act` is what the user does in the open window.
    private static func page(_ name: String, _ route: Route, _ sample: @escaping @MainActor () -> CodexSample,
                             prepare: @escaping @MainActor (AppStore) async -> Void = { _ in },
                             act: @escaping @MainActor (AppStore) async -> Void) -> Scene {
        Scene(name: "window-" + name, surface: .window(route), mood: .fine, prepare: prepare, sample: { _ in sample() }, act: { store, _ in await act(store) })
    }

    private static func ask(_ store: AppStore) {
        // Only from the panel does the question open the page of the repository.
        store.surfaceAppeared(.window)
        if let row = store.attention.first(where: { $0.code == "codex_not_trusted" }) { store.fix(row) }
    }

    private static func letCodexUse(_ store: AppStore) async {
        ask(store)
        guard let question = store.confirmation else { return }
        store.accept(question)
        try? await Task.sleep(for: .seconds(1))
    }

    /// The Connect page after the user has chosen this folder in ~/dev.
    private static func scan(_ folder: String, in store: AppStore) async {
        await store.loadImports().value
        await store.scan(folder: URL(fileURLWithPath: NSHomeDirectory() + "/dev/" + folder).standardizedFileURL).value
    }

    private static func connect(in store: AppStore) async {
        guard let repo = store.scan.value?.repos.first else { return }
        await store.connect(repo).value
    }

    /// The change and its restore, newest first.
    private static func changes() -> ChangedSample {
        let settings: [ChangedSample.Row] = [
            ["kind": "codex_trust", "vendor": "codex", "entry_type": "file", "original_path": NSHomeDirectory() + "/.codex/config.toml"],
        ]
        func backup(_ id: String, _ kind: String, _ secondsAgo: Double) -> ChangedSample.Row {
            ["id": id, "kind": kind, "created_at": ChangedSample.time(secondsAgo), "completed_at": ChangedSample.time(secondsAgo - 1),
             "repo_slug": "web-app", "repo_path": "", "items": settings, "size_bytes": 2_300]
        }
        return ChangedSample { $0.moreBackups = [backup("trust", "trust", 40), backup("taken-back", "restore", 400), backup("trust-before", "trust", 500)] }
    }
}

/// `Sample` with a Codex that does not trust the folder of one repository.
@MainActor
private final class CodexSample: PartialBackend {
    enum Command { case works, fails, hangs }

    private let sample = Sample(.fine)
    private let repo: String
    private let command: Command
    /// In the words of the command line tool.
    private var trust: String

    init(_ repo: String, trust: String = "not_trusted", command: Command = .works) {
        (self.repo, self.trust, self.command) = (repo, trust, command)
    }

    func status() async throws -> StatusSnapshot {
        try changed(await sample.status()) { json in
            let isConnected = EditedSample.rows(json["repos"]).contains { $0["slug"] as? String == repo }
            json["attention"] = isConnected && trust != "trusted" ? [row] : []
        }
    }

    private var row: [String: Any] {
        ["code": "codex_not_trusted", "severity": "info", "title": "Codex does not use the servers of \(repo)", "repo": repo,
         "command": "mcpscope trust \(repo)",
         "detail": trust == "refused" ? "You told Codex not to trust the folder, so it ignores the settings in it."
             : "It ignores the settings of a folder that it does not trust. Codex asks for that in a terminal, and other apps do not."]
    }

    /// A link to another file is what stops this change most often.
    func trustCodex(repoPath: String) async throws -> TrustResult {
        switch command {
        case .works: break
        case .hangs: try await Task.sleep(for: .seconds(3600))
        case .fails: throw CLIRunnerError.executionFailed(code: 1, stderr: """
            This lets Codex trust ~/dev/\(repo). Codex then uses all settings in its .codex folder, not only the ones of MCPScope.
            mcpscope: MCPScope does not change ~/.codex/config.toml, because it is a link to another file. Codex trusts the folder when this stands there:
              [projects."/Users/alice/dev/\(repo)"]
              trust_level = "trusted"
            """)
        }
        trust = "trusted"
        return try JSONDecoder().decode(TrustResult.self, from: Data(#"{"repo":"\#(repo)","codex_trust":"trusted","backup_id":"trust"}"#.utf8))
    }

    func adopt(repoPath: String, agents: [String], fromConfig: String?, planSHA: String?, claudeLocalFallback: Bool, takeoverForeign: Bool,
               pruneGlobal: Bool, shadowOnly: Bool, confirm: [String], dryRun: Bool) async throws -> AdoptResult {
        let result = try await sample.adopt(
            repoPath: repoPath, agents: agents, fromConfig: fromConfig, planSHA: planSHA, claudeLocalFallback: claudeLocalFallback,
            takeoverForeign: takeoverForeign, pruneGlobal: pruneGlobal, shadowOnly: shadowOnly, confirm: confirm, dryRun: dryRun
        )
        return try changed(result) { $0["codex_trust"] = trust }
    }

    func doctor() async throws -> DoctorReport {
        try changed(await sample.doctor()) { json in
            guard trust != "trusted" else { return }
            json["checks"] = EditedSample.rows(json["checks"]).map { check in
                guard check["name"] as? String == "codex.trust" else { return check }
                return check.merging(["status": "warn", "message": "Codex does not trust these folders yet, so it ignores their settings: ~/dev/\(repo)."]) { $1 }
            }
        }
    }

    func ensureInitialized() async throws {}
    func activity() async throws -> [ActivityEvent] { try await sample.activity() }
    func serviceStatus() async throws -> ServiceStatus { try await sample.serviceStatus() }
    func version() async throws -> VersionInfo { try await sample.version() }
    func checkConfigFiles() async throws -> ConfigFilesReport { try await sample.checkConfigFiles() }
    func backups() async throws -> [BackupRecord] { try await sample.backups() }
    func onboardPlan() async throws -> OnboardPlan { try await sample.onboardPlan() }
    func scan(rootPath: String, depth: Int) async throws -> ScanReport { try await sample.scan(rootPath: rootPath, depth: depth) }
    func audit(repoPath: String?) async throws -> AuditReport {
        try changed(await sample.audit(repoPath: repoPath)) { json in
            let conflict = ["severity": "warning", "code": "codex_missing_trust_row", "vendor": "codex", "message": "x"]
            json["repos"] = EditedSample.rows(json["repos"]).map { audit in
                guard audit["slug"] as? String == repo, trust != "trusted" else { return audit }
                return audit.merging(["conflicts": EditedSample.rows(audit["conflicts"]) + [conflict]]) { $1 }
            }
        }
    }
}
