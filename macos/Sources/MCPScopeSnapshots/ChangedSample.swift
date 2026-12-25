import Foundation
import MCPScopeCore

/// `Sample` with other answers, for states of the pages Overview, Health and Backups that are not worth a mood. It
/// changes the answers of `Sample` and does not repeat them.
@MainActor
final class ChangedSample: PartialBackend {
    typealias Row = [String: Any]
    typealias Edit = @MainActor (inout Row) -> Void
    enum Command { case doctor, rewrite, restart, activity, backups }

    /// Changes the status.
    var editStatus: Edit = { _ in }
    /// Changes one check of doctor.
    var editCheck: Edit = { _ in }
    /// Checks of doctor that `Sample` does not have.
    var moreChecks: [Row] = []
    /// Changes the review of the folder of one repository.
    var editAudit: Edit = { _ in }
    /// Changes what MCPScope knows about one config file.
    var editFile: Edit = { _ in }
    /// The requests of the agents instead of those of `Sample`, newest first.
    var requests: [Row]?
    /// Backups that `Sample` does not have, newest first.
    var moreBackups: [Row] = []
    /// These commands still run when the picture is taken.
    var endless: Set<Command> = []
    /// Why these commands fail.
    var broken: [Command: String] = [:]
    /// How often the state can be read before somebody takes the files of MCPScope away. Then no command works.
    var readableTimes = Int.max

    private let sample: Sample
    private var wasRewritten = false

    init(_ mood: Sample.Mood = .fine, _ change: (ChangedSample) -> Void = { _ in }) {
        sample = Sample(mood)
        change(self)
    }

    static func time(_ secondsAgo: Double) -> String {
        ISO8601DateFormatter().string(from: Date(timeIntervalSinceNow: -secondsAgo))
    }

    // MARK: Answers

    func status() async throws -> StatusSnapshot {
        readableTimes -= 1
        try await run()
        return try change(await sample.status(), editStatus)
    }

    func doctor() async throws -> DoctorReport {
        try await run(.doctor)
        return try change(await sample.doctor()) { $0["checks"] = moreChecks + edited($0["checks"], by: editCheck) }
    }

    func checkConfigFiles() async throws -> ConfigFilesReport {
        try await run()
        return try await files(old: wasRewritten ? "unchanged" : "drift")
    }

    func renderAll() async throws -> ConfigFilesReport {
        try await run(.rewrite)
        wasRewritten = true
        return try await files(old: "updated")
    }

    private func files(old: String) async throws -> ConfigFilesReport {
        try change(await sample.checkConfigFiles()) { report in
            report["actions"] = edited(report["actions"]) { file in
                editFile(&file)
                if file["status"] as? String == "drift" { file["status"] = old }
            }
        }
    }

    func activity() async throws -> [ActivityEvent] {
        try await run(.activity)
        guard let requests else { return try await sample.activity() }
        return try requests.map(decode)
    }

    func backups() async throws -> [BackupRecord] {
        try await run(.backups)
        return try moreBackups.map(decode) + (await sample.backups())
    }

    func restartService() async throws -> ServiceStatus {
        try await run(.restart)
        return try await sample.serviceStatus()
    }

    /// One server stays, because somebody else uses it now.
    func restore(backupID: String) async throws -> RestoreResult {
        try decode(["backup_id": backupID, "restored_items": ["settings"], "removed_paths": [String](), "undo_backup_id": "undo",
                    "skipped": ["playwright stays, because api-server uses it now."]])
    }

    /// The service refuses one server.
    func syncBroker() async throws -> SyncResult {
        try decode(["created": ["figma"], "skipped": ["notion"], "errors": ["linear: the address must start with https"]])
    }

    func ensureInitialized() async throws {}
    func version() async throws -> VersionInfo { try await sample.version() }
    func audit(repoPath: String?) async throws -> AuditReport {
        try change(await sample.audit(repoPath: repoPath)) { $0["repos"] = edited($0["repos"], by: editAudit) }
    }
    func serviceStatus() async throws -> ServiceStatus { try await sample.serviceStatus() }
    func cliLinkStatus() async -> CLILinkStatus { await sample.cliLinkStatus() }
    func onboardPlan() async throws -> OnboardPlan { try await sample.onboardPlan() }

    // MARK: Changes

    private func run(_ command: Command? = nil) async throws {
        if readableTimes < 0 {
            throw CLIRunnerError.executionFailed(code: 1, stderr: "mcpscope: open ~/.mcpscope/manifest.json: permission denied")
        }
        if let reason = command.flatMap({ broken[$0] }) { throw CLIRunnerError.executionFailed(code: 1, stderr: "mcpscope: \(reason)") }
        while let command, endless.contains(command) { try await Task.sleep(for: .seconds(1)) }
    }

    private func change<T: Codable>(_ value: T, _ edit: Edit) throws -> T {
        var json = try JSONSerialization.jsonObject(with: JSONEncoder().encode(value)) as? Row ?? [:]
        edit(&json)
        return try decode(json)
    }

    private func decode<T: Decodable>(_ json: Row) throws -> T {
        try JSONDecoder().decode(T.self, from: JSONSerialization.data(withJSONObject: json))
    }

    private func edited(_ rows: Any?, by edit: Edit) -> [Row] {
        (rows as? [Row] ?? []).map { row in
            var row = row
            edit(&row)
            return row
        }
    }
}
