import Foundation
import MCPScopeCore

enum PanelTab: String, CaseIterable, Identifiable {
    case repos = "Repos"
    case accounts = "Accounts & Cache"
    case scan = "Scan"
    case doctor = "Doctor"

    var id: String { rawValue }
}

@MainActor
final class MenuModel: ObservableObject {
    @Published var selectedTab: PanelTab = .repos
    @Published private(set) var snapshot: StatusSnapshot?
    @Published private(set) var serviceStatus: ServiceStatus?
    @Published private(set) var scanReport: ScanReport?
    @Published private(set) var scannedRepoAudits: [String: RepoAudit] = [:]
    @Published private(set) var doctorReport: DoctorReport?
    @Published private(set) var verifyResults: [String: VerifyReport] = [:]
    @Published private(set) var lastBackupID: String?
    @Published var confirmingAdoptRepoRoot: String?
    @Published var pruneGlobalOnAdopt: Bool = false
    @Published var claudeLocalFallback = false
    @Published private(set) var busy = false
    @Published private(set) var statusBanner: String?
    @Published private(set) var errorBanner: String?

    private var runner: CLIRunner?
    private var refreshTimer: Timer?
    private let daemonManager: BundledDaemonManager

    init(daemonManager: BundledDaemonManager) {
        self.daemonManager = daemonManager
        do {
            self.runner = try CLIRunner()
        } catch {
            self.errorBanner = error.localizedDescription
        }
        refresh(clearErrors: true)
        refreshTimer = Timer.scheduledTimer(withTimeInterval: 60, repeats: true) { [weak self] _ in
            Task { @MainActor in self?.refresh(clearErrors: false) }
        }
    }

    var menuBarBadge: String {
        guard let snap = snapshot else { return "" }
        let killedCount = snap.catalog.filter(\.killed).count
        if killedCount > 0 {
            return " \(killedCount)!"
        }
        if !snap.brokerReachable {
            return " off"
        }
        let enabledCount = snap.repos.reduce(0) { acc, repo in
            acc + repo.servers.filter(\.enabled).count
        }
        return enabledCount > 0 ? " \(enabledCount)" : ""
    }

    func dismissBanners() {
        errorBanner = nil
        statusBanner = nil
    }

    func refresh(clearErrors: Bool = true) {
        guard let runner, !busy else { return }
        busy = true
        Task {
            defer { busy = false }
            if daemonManager.supportsLaunchAgent {
                serviceStatus = try? await runner.serviceStatus()
            }
            do {
                // Let status discover a legacy manifest before init creates a new one.
                do {
                    snapshot = try await runner.status()
                } catch CLIRunnerError.executionFailed where snapshot == nil {
                    try await runner.ensureInitialized()
                    snapshot = try await runner.status()
                }
                if clearErrors {
                    errorBanner = nil
                }
            } catch {
                errorBanner = error.localizedDescription
            }
        }
    }

    func setBackgroundService(enabled: Bool) {
        guard let runner, daemonManager.supportsLaunchAgent, !busy else { return }
        busy = true
        Task {
            defer { busy = false }
            do {
                if enabled {
                    try await daemonManager.stopForHandoff()
                    serviceStatus = try await runner.installService()
                } else {
                    serviceStatus = try await runner.uninstallService()
                }
                await daemonManager.ensureRunning(afterUninstall: !enabled)
                statusBanner = enabled ? "Background service installed" : "Background service removed"
                errorBanner = nil
            } catch {
                // Restore app management if installation failed before writing the plist.
                await daemonManager.ensureRunning()
                serviceStatus = try? await runner.serviceStatus()
                statusBanner = nil
                errorBanner = error.localizedDescription
            }
            do {
                snapshot = try await runner.status()
            } catch {
                errorBanner = errorBanner ?? error.localizedDescription
            }
        }
    }

    func toggleServer(repo: String, server: String, enabled: Bool, exposure: String? = nil) {
        guard let runner, !busy else { return }
        busy = true
        Task {
            defer { busy = false }
            do {
                let res = try await runner.toggle(repo: repo, server: server, enabled: enabled, exposure: exposure)
                let timing = res.appliesTo == "live" ? "applied live" : "applies to new sessions"
                let target = "\(res.repo)/\(res.server)"
                let state = res.enabled ? "ON" : "OFF"
                if res.exposure == "gateway" {
                    statusBanner = "\(target) \(state) (Gateway) — \(timing)"
                } else if exposure == "native" {
                    statusBanner = "\(target) promoted to Native — \(timing)"
                } else {
                    statusBanner = "\(target) \(state) — \(timing)"
                }
                errorBanner = nil
                snapshot = try await runner.status()
            } catch {
                errorBanner = error.localizedDescription
            }
        }
    }

    func setKillSwitch(server: String, killed: Bool) {
        guard let runner, !busy else { return }
        busy = true
        Task {
            defer { busy = false }
            do {
                let res = try await runner.setKill(server: server, killed: killed)
                statusBanner = res.killed
                    ? "Kill switch ON for \(res.server) (0 tools immediately, zero git diff)"
                    : "Re-enabled \(res.server) in MCPScope daemon"
                errorBanner = nil
                snapshot = try await runner.status()
            } catch {
                errorBanner = error.localizedDescription
            }
        }
    }

    func loginServer(server: String) {
        guard let runner else { return }
        Task {
            busy = true
            defer { busy = false }
            do {
                try await runner.loginBroker(server: server)
                statusBanner = "Browser OAuth started for \(server) — shared once across Claude, Codex & AGY"
                errorBanner = nil
                snapshot = try await runner.status()
            } catch {
                errorBanner = error.localizedDescription
            }
        }
    }

    func logoutServer(server: String) {
        guard let runner else { return }
        Task {
            busy = true
            defer { busy = false }
            do {
                try await runner.logoutBroker(server: server)
                statusBanner = "Signed out of \(server) (encrypted token & cache cleared)"
                errorBanner = nil
                snapshot = try await runner.status()
            } catch {
                errorBanner = error.localizedDescription
            }
        }
    }

    func clearCache(server: String? = nil) {
        guard let runner else { return }
        Task {
            busy = true
            defer { busy = false }
            do {
                let res = try await runner.clearCache(server: server)
                statusBanner = "Cleared \(res.cleared) RAM cache entry(ies)"
                errorBanner = nil
                snapshot = try await runner.status()
            } catch {
                errorBanner = error.localizedDescription
            }
        }
    }

    func setTier2Cache(enabled: Bool) {
        guard let runner else { return }
        Task {
            busy = true
            defer { busy = false }
            do {
                let st = try await runner.setTier2Cache(enabled: enabled)
                statusBanner = st.tier2Enabled
                    ? "Tier 2 read-only tools/call cache ON (auto-invalidated on writes)"
                    : "Tier 2 tools/call cache set to Shadow Telemetry only"
                errorBanner = nil
                snapshot = try await runner.status()
            } catch {
                errorBanner = error.localizedDescription
            }
        }
    }

    func scanFolder(url: URL) {
        guard let runner else { return }
        selectedTab = .scan
        confirmingAdoptRepoRoot = nil
        Task {
            busy = true
            defer { busy = false }
            do {
                let rep = try await runner.scan(rootPath: url.path)
                scanReport = rep
                var audits: [String: RepoAudit] = [:]
                let uniqueRoots = Array(Set(rep.configs.map(\.repoRoot).filter { !$0.isEmpty })).sorted()
                for root in uniqueRoots {
                    if let aud = try? await runner.audit(repoPath: root), let first = aud.repos.first {
                        audits[root] = first
                    }
                }
                if uniqueRoots.isEmpty, let aud = try? await runner.audit(repoPath: url.path), let first = aud.repos.first {
                    audits[url.path] = first
                }
                scannedRepoAudits = audits
                statusBanner = "Scanned \(url.lastPathComponent): \(rep.configs.count) config(s) across \(max(uniqueRoots.count, audits.count)) repo(s)"
                errorBanner = nil
            } catch {
                errorBanner = error.localizedDescription
            }
        }
    }

    func migrateLegacyHome() {
        guard let runner else { return }
        Task {
            busy = true
            defer { busy = false }
            do {
                let res = try await runner.migrateHome(dryRun: false)
                // Restart any owned daemon so it picks up the migrated home & vault,
                // and surface a clear warning if an external legacy daemon still holds :8787.
                let daemonWarning = await daemonManager.restartAfterMigration(using: runner)
                if daemonManager.supportsLaunchAgent {
                    serviceStatus = try? await runner.serviceStatus()
                }
                lastBackupID = res.backupID.flatMap { $0.isEmpty ? nil : $0 }
                var message = res.alreadyMigrated
                    ? "Legacy home already migrated"
                    : "Migrated \(res.migratedFiles.count) files and cleaned \(res.cleanedLegacyStubs.count) legacy stubs"
                if !res.skipped.isEmpty {
                    message += " • \(res.skipped.count) skipped"
                }
                if let daemonWarning, !daemonWarning.isEmpty {
                    errorBanner = daemonWarning
                } else {
                    errorBanner = nil
                }
                statusBanner = message
                snapshot = try await runner.status()
            } catch {
                errorBanner = error.localizedDescription
            }
        }
    }

    func adoptRepo(
        repoRoot: String,
        planSHA: String?,
        claudeLocalFallback: Bool = false,
        takeoverForeign: Bool,
        pruneGlobal: Bool,
        shadowOnly: Bool
    ) {
        guard let runner else { return }
        Task {
            busy = true
            defer { busy = false }
            do {
                let res = try await runner.adopt(
                    repoPath: repoRoot,
                    planSHA: planSHA,
                    claudeLocalFallback: claudeLocalFallback,
                    takeoverForeign: takeoverForeign,
                    pruneGlobal: pruneGlobal,
                    shadowOnly: shadowOnly
                )
                confirmingAdoptRepoRoot = nil
                if let bid = res.backupID, !bid.isEmpty {
                    lastBackupID = bid
                }
                if res.mode == "track_only" {
                    statusBanner = "Tracking \(res.slug) read-only (0 repo files changed)"
                } else {
                    var msg = "Adopted \(res.slug): \(res.adoptedServers.count) server(s) routed via MCPScope"
                    if let preserved = res.preservedDirect, !preserved.isEmpty {
                        msg += " • \(preserved.count) local/direct preserved"
                    }
                    statusBanner = msg
                }
                errorBanner = nil
                snapshot = try await runner.status()
                selectedTab = .repos
            } catch {
                errorBanner = error.localizedDescription
            }
        }
    }

    func restoreLastBackup() {
        guard let runner, let bid = lastBackupID else { return }
        Task {
            busy = true
            defer { busy = false }
            do {
                let res = try await runner.restore(backupID: bid)
                statusBanner = "Restored backup \(res.backupID) (\(res.restoredItems.count) restored, \(res.removedPaths.count) removed)"
                lastBackupID = nil
                errorBanner = nil
                snapshot = try await runner.status()
            } catch {
                errorBanner = error.localizedDescription
            }
        }
    }

    func verifyProxy(repo: String, server: String, killTest: Bool) {
        guard let runner else { return }
        let key = "\(repo)/\(server)"
        Task {
            busy = true
            defer { busy = false }
            do {
                let rep = try await runner.verify(repo: repo, server: server, killTest: killTest)
                verifyResults[key] = rep
                if rep.ok {
                    let tools = rep.liveProbe?.upstreamToolCount ?? 0
                    let ms = rep.liveProbe?.latencyMS ?? 0
                    statusBanner = "\(rep.verdict): \(key) via mcpscope (\(tools) tools, \(ms)ms)"
                    errorBanner = nil
                } else {
                    errorBanner = rep.failures.first ?? "Verification failed for \(key)"
                }
                snapshot = try await runner.status()
            } catch {
                errorBanner = error.localizedDescription
            }
        }
    }

    func removeRepo(slug: String, clean: Bool) {
        guard let runner else { return }
        Task {
            busy = true
            defer { busy = false }
            do {
                try await runner.removeRepo(slug: slug, clean: clean)
                statusBanner = clean ? "Removed \(slug) and cleaned mcpscope stubs" : "Removed \(slug) from manifest"
                errorBanner = nil
                snapshot = try await runner.status()
            } catch {
                errorBanner = error.localizedDescription
            }
        }
    }

    func runDoctor() {
        guard let runner else { return }
        Task {
            busy = true
            defer { busy = false }
            do {
                doctorReport = try await runner.doctor()
                errorBanner = nil
            } catch {
                errorBanner = error.localizedDescription
            }
        }
    }

    func renderAll() {
        guard let runner else { return }
        Task {
            busy = true
            defer { busy = false }
            do {
                try await runner.renderAll()
                statusBanner = "Rendered all managed repos & linked worktrees"
                errorBanner = nil
                snapshot = try await runner.status()
                doctorReport = try await runner.doctor()
            } catch {
                errorBanner = error.localizedDescription
            }
        }
    }
}
