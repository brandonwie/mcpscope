import Foundation
import MCPScopeCore

/// The Health page in words.
public struct HealthSummary: Equatable, Sendable {
    /// What is wrong, the worst first, then what the user has paused, then what needs nobody.
    public let findings: [HealthFinding]
    /// One sentence for each check that is fine.
    public let fine: [String]
    /// Not all checks have ended once, so there can be more findings in a moment.
    public var isChecking = false

    /// The one line for all checks that are fine. Nil when there is none.
    public var fineTitle: String? {
        switch fine.count {
        case 0: return nil
        case 1: return "1 check is fine"
        default: return "\(findings.isEmpty ? "All " : "")\(fine.count) checks are fine"
        }
    }
}

extension AppStore {
    /// What the status, the checks, the config files and the settings of the agents say together. The status is there
    /// at once. The others need up to ten seconds, and they join it when all of them have ended once, so that no line
    /// moves when the slowest one is ready.
    ///
    /// A check is a moment in the past, but the status is live. So the status wins: a problem that both know has the
    /// words of the Overview, the panel and `mcpscope status`, and it is gone as soon as the user has repaired it.
    public var healthSummary: HealthSummary {
        var lines = answer().lines.filter { $0.glyph != .fine && $0.id != "reading" }
        // The answer only says that the service starts. The servers that need somebody still do.
        if isServiceStarting { lines += attention.filter { $0.server != nil || $0.repo != nil }.map(line) }
        guard health.hasEnded, configFiles.hasEnded, audit.hasEnded else {
            return HealthSummary(findings: inOrder(lines.map(finding)), fine: [], isChecking: true)
        }
        let checks = health.value?.checks ?? []
        let hasGoodSettings = !checks.contains { $0.name == "manifest.validate" && $0.result != .ok }
        // Only the check knows where the mistake in the settings file is, and what brings the file back.
        if !hasGoodSettings { lines.removeAll { $0.id == Answer.Line.unreadable || $0.problem?.code == "settings_damaged" } }
        // Only the report about the config files names them. It says nothing about a file that MCPScope could not write
        // because of an error.
        if configFiles.error == nil {
            let named = Set((configFiles.value?.files ?? []).filter { $0.state == .outOfDate || $0.isLeftAlone }.map(\.repo))
            lines.removeAll { line in
                guard let problem = line.problem else { return false }
                let covered = problem.repo.map(named.contains) ?? !named.isEmpty
                return (problem.isAboutConfigFiles || problem.missesConfigFiles) && covered
            }
        }
        var findings = lines.map(finding), fine: [String] = []
        var known = Set(findings.map(\.id))
        for check in checks {
            if check.name == "codex.trust", attention.contains(where: { $0.ignoredByCodex != nil || $0.code == "codex_worktree_refused" }) { continue }
            if check.result == .ok {
                if check.name == "t3code.servers", attention.contains(where: { $0.code.hasSuffix("_in_t3code") }) { continue }
            }
            let subject = HealthSummary.subject(of: check)
            // The status says it already, or the server is gone since the check.
            guard !known.contains(subject), check.server.map({ server($0) != nil }) ?? true else { continue }
            // A key store that opens is fine, but the next check can find that nobody can save in it.
            if check.result != .ok { known.insert(subject) }
            let found = self.findings(from: check)
            findings += found
            if found.isEmpty, check.result == .ok { fine.append(check.message ?? check.title) }
        }
        if let error = health.error, !known.contains(Answer.Line.unreadable) {
            findings.append(HealthFinding(id: "checks", glyph: .problem, title: "MCPScope could not run the checks", detail: error))
        }
        let detours = detours
        findings += detours
        if let error = audit.error {
            // Without its own settings MCPScope cannot look, and that is said above.
            if hasGoodSettings, health.error == nil {
                findings.append(HealthFinding(id: "around", glyph: .problem, title: "MCPScope could not look into the settings of your agents",
                                              detail: error))
            }
        } else if detours.isEmpty {
            fine.append("No other settings of your agents get in the way.")
        }
        return HealthSummary(findings: inOrder(findings), fine: fine)
    }

    /// The worst first. Equal ranks keep their order, so nothing moves while the user looks.
    private func inOrder(_ findings: [HealthFinding]) -> [HealthFinding] {
        findings.enumerated().sorted { ($0.element.rank, $0.offset) < ($1.element.rank, $1.offset) }.map(\.element)
    }

    /// A line of the answer on the Overview.
    private func finding(_ line: Answer.Line) -> HealthFinding {
        let repair: HealthFinding.Repair?
        if let item = line.problem, item.code == "codex_worktree_refused" {
            return HealthFinding(id: item.id, glyph: line.glyph, title: line.title, detail: line.detail, command: item.command)
        }
        switch line.problem {
        case let item? where item.code == "settings_damaged": repair = settingsFile
        case nil where line.id == Answer.Line.unreadable: repair = .readAgain
        case let item? where item.missesConfigFiles || item.code == "off_in_codex" || item.fileRepair == .rewriteFiles:
            repair = .rewriteConfigFiles
        case let item? where item.fileRepair == .review: repair = item.repo.flatMap(review)
        case let item? where item.action != nil || item.server != nil || item.repo != nil: repair = .fix(item)
        // The button would be Show Details, and it leads to this page.
        default: repair = nil
        }
        // A service that starts is the same line as one that does not run, and an old check of it says nothing new.
        let id = line.problem.map(HealthSummary.subject) ?? (line.id == "starting" ? "service" : line.id)
        // Without a button, a command of MCPScope would only run these checks. Any other one repairs what no button can.
        let command = repair == .rewriteConfigFiles ? self.command(for: .global(.configFiles))
            : line.problem.flatMap { repair == nil && $0.command.hasPrefix("mcpscope ") ? nil : $0.command }
        return HealthFinding(id: id, glyph: line.glyph, title: line.title, detail: line.detail, repair: repair, command: command)
    }

    /// Empty when the check is fine, or when the status says that it is fine by now.
    private func findings(from check: DoctorCheck) -> [HealthFinding] {
        if check.name == "render.drift" { return fileFindings(check) }
        if check.name == "render.lost" { return lostServers(check) }
        guard check.result != .ok, !(isServiceStarting && check.name == "broker.servers") else { return [] }
        if let server = check.server.flatMap(server) { return [finding(about: server, check)].compactMap { $0 } }
        switch check.name {
        case "manifest.validate" where hasLegacyHome:
            return [HealthFinding(check, glyph: .critical, repair: .moveData)]
        // The status says these two in the same words. An older one does not look at the key store.
        case "manifest.validate":
            // A restore of a backup needs settings that MCPScope can read, so the user has to repair the file.
            return [HealthFinding(id: "settings", glyph: .critical, title: "MCPScope cannot use its settings file", detail: check.wholeText,
                                  repair: settingsFile, command: check.advisedCommand)]
        case "vault.open", "vault.save":
            // It is a warning while the service can work, and when only this program may not see the store.
            return [HealthFinding(id: "key store", glyph: check.result == .failure ? .critical : .problem,
                                  title: "MCPScope cannot \(check.name == "vault.open" ? "open" : "save into") its key store", detail: check.wholeText,
                                  command: check.advisedCommand)]
        // The service has started since the check. While it does not run, the status says so, with the right button, or it
        // says what has to be repaired first.
        case "broker.health" where snapshot?.brokerReachable == true || startObstacle != nil || hasLegacyHome:
            return []
        case "service.program":
            return [HealthFinding(check, repair: canKeepRunning ? .repairService : nil)]
        case "broker.servers":
            return [HealthFinding(check, repair: startObstacle == nil ? .restartService : nil)]
        case "broker.config":
            return [HealthFinding(check, help: check.remediation, repair: settingsFile)]
        // The status has a row for each server and for each repository that this is about.
        case "t3code.servers":
            return []
        // The status calls it a note too. It leaves out the worktrees, and a repository where nothing is on.
        case "codex.trust" where check.detail.hasPrefix("missing"):
            return [HealthFinding(check, glyph: .note)]
        // The doctor names the same code and server as the status. Another server may only be in the checks.
        case "codex.servers" where attention.contains(where: { check.detail == "\($0.code): \($0.server ?? "")" }):
            return []
        case "render.published", "render.left", "render.two_writers":
            return [folderFinding(check)]
        case "claude.needs_auth_cache":
            let file = check.detail.firstMatch(of: #/ in (.+\.json)/#).map { String($0.1) }
            return [HealthFinding(check, help: check.remediation, repair: file.map { .showInFinder(path: $0) })]
        default:
            return [HealthFinding(check)]
        }
    }

    private var settingsFile: HealthFinding.Repair? { snapshot.map { .showInFinder(path: $0.manifestPath) } }

    /// The status has a problem only for a server that somebody uses. The checks look at all servers.
    private func finding(about server: CatalogServerRow, _ check: DoctorCheck) -> HealthFinding? {
        let name = server.name, isUsed = !use(of: server.name).active.isEmpty
        if isSigningIn(to: name) {
            return HealthFinding(id: check.name, glyph: .working, title: "Signing in to \(name)",
                                 detail: "Finish the sign-in in your browser.", repair: .signIn(name))
        }
        let isMissing = check.detail.contains("not registered")
        let isFineNow = !server.isPaused && server.lastError == nil && [.signedIn, .secretStored, .notNeeded].contains(server.signIn)
        guard isMissing || !isFineNow else { return nil }
        let repair: HealthFinding.Repair
        if server.isPaused {
            repair = .resume(name)
        } else if isMissing {
            repair = .tellService
        } else if check.detail.contains("needs login") {
            repair = .signIn(name)
        } else if check.detail.contains("vaulted header") {
            repair = .enterKey(name)
        } else {
            repair = .open(.servers(name))
        }
        return HealthFinding(check, glyph: server.isPaused ? .paused : isUsed ? .problem : nil,
                             help: isUsed ? nil : "No agent uses it through MCPScope now.", repair: repair)
    }
}

extension HealthSummary {
    /// What a check or a problem is about. The status and a check can speak about the same thing.
    fileprivate static func subject(of check: DoctorCheck) -> String {
        if let server = check.server { return "server \(server)" }
        switch check.name {
        case "manifest.validate": return "settings"
        case "vault.open", "vault.save": return "key store"
        case "broker.health", "broker.config": return "service"
        // There can be one for each server or folder.
        default: return check.id
        }
    }

    fileprivate static func subject(of item: AttentionItem) -> String {
        if item.isRemark { return item.id }
        if item.isAboutConfigFiles { return item.repo.map { "files \($0)" } ?? item.code }
        if let server = item.server { return "server \(server)" }
        if let repo = item.repo { return "repository \(repo)" }
        if item.code.hasPrefix("service") { return "service" }
        switch item.code {
        case "settings_damaged", "settings_newer", "old_data": return "settings"
        case "key_store_damaged": return "key store"
        default: return item.code
        }
    }
}
