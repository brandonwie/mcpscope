import Foundation
import MCPScopeCore

enum PanelTab: String, CaseIterable, Identifiable {
    case repos = "Repos"
    case accounts = "Accounts & Cache"
    case scan = "Scan"
    case doctor = "Doctor"

    var id: String { rawValue }
}

struct PendingConfirm {
    let title: String
    let message: String
    let button: String
    let action: () -> Void
}

struct PendingStdioApproval: Equatable {
    let repoSlug: String
    let serverName: String
    let commandPreview: String
}

@MainActor
final class MenuModel: ObservableObject {
    @Published var selectedTab: PanelTab = .repos
    @Published private(set) var snapshot: StatusSnapshot?
    @Published private(set) var serviceStatus: ServiceStatus?
    @Published private(set) var cliLinkStatus: CLIRunner.CLILinkStatus?
    @Published private(set) var onboardPlan: OnboardPlan? {
        didSet {
            // Consent to vault or prune applies only to the reviewed plan.
            onboardVaultHeaders = false
            onboardPruneGlobal = false
            if let plan = onboardPlan {
                selectedOnboardIDs = Set(plan.candidates.filter { !$0.alreadyInCatalog && $0.importable }.map(\.id))
            } else {
                selectedOnboardIDs = []
            }
        }
    }
    @Published var selectedOnboardIDs: Set<String> = []
    @Published var onboardVaultHeaders: Bool = false {
        didSet {
            guard let plan = onboardPlan else { return }
            let vaultIDs = Set(plan.candidates.filter { !$0.alreadyInCatalog && !$0.importable && $0.vaultImportable }.map(\.id))
            if onboardVaultHeaders {
                selectedOnboardIDs.formUnion(vaultIDs)
            } else {
                selectedOnboardIDs.subtract(vaultIDs)
            }
        }
    }
    @Published var onboardPruneGlobal: Bool = false
    @Published private(set) var scanReport: ScanReport?
    @Published private(set) var scannedRepoAudits: [String: RepoAudit] = [:]
    @Published private(set) var doctorReport: DoctorReport?
    @Published private(set) var verifyResults: [String: VerifyReport] = [:]
    @Published private(set) var lastBackupID: String?
    @Published var confirmingAdoptRepoRoot: String?
    @Published var pendingStdioApproval: PendingStdioApproval?
    @Published private(set) var pendingConfirm: PendingConfirm?
    @Published var pruneGlobalOnAdopt: Bool = false
    @Published var claudeLocalFallback = false
    @Published private(set) var busy = false
    @Published private(set) var statusBanner: String?
    @Published private(set) var errorBanner: String?

    private var activeTaskCount = 0
    private var didAutoCheckGlobal = false
    private var runner: CLIRunner?
    private var refreshTimer: Timer?
    private let daemonManager: BundledDaemonManager

    private func runExclusive(_ work: @escaping (CLIRunner) async -> Void) {
        guard let runner, activeTaskCount == 0 else { return }
        activeTaskCount += 1
        busy = true
        Task {
            defer {
                activeTaskCount = max(0, activeTaskCount - 1)
                busy = activeTaskCount > 0
            }
            await work(runner)
        }
    }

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

    func refresh(clearErrors: Bool = true, includeDoctor: Bool = false) {
        runExclusive { runner in
            self.cliLinkStatus = CLIRunner.cliLinkStatus(for: runner.binaryURL)
            if self.daemonManager.supportsLaunchAgent {
                self.serviceStatus = try? await runner.serviceStatus()
            }
            do {
                // Let status discover a legacy manifest before init creates a new one.
                do {
                    self.snapshot = try await runner.status()
                } catch CLIRunnerError.executionFailed where self.snapshot == nil {
                    try await runner.ensureInitialized()
                    self.snapshot = try await runner.status()
                }
                // On brand-new installs (empty catalog & no repos), run read-only Zero-TCC
                // global discovery automatically so first-run setup surfaces existing MCPs immediately.
                if let snap = self.snapshot, snap.repos.isEmpty, snap.catalog.isEmpty,
                   self.onboardPlan == nil, !self.didAutoCheckGlobal {
                    self.didAutoCheckGlobal = true
                    self.onboardPlan = try? await runner.onboardPlan()
                }
                if includeDoctor {
                    self.doctorReport = try await runner.doctor()
                }
                if clearErrors {
                    self.errorBanner = nil
                }
            } catch {
                self.errorBanner = error.localizedDescription
            }
        }
    }

    func toggleCLILink() {
        runExclusive { runner in
            let current = CLIRunner.cliLinkStatus(for: runner.binaryURL)
            do {
                if current.installed {
                    try CLIRunner.uninstallCLILink(binaryURL: runner.binaryURL, at: current.linkPath)
                    self.statusBanner = "Removed CLI link \(current.linkPath)"
                } else {
                    try CLIRunner.installCLILink(binaryURL: runner.binaryURL, at: current.linkPath)
                    let updated = CLIRunner.cliLinkStatus(for: runner.binaryURL)
                    let shortPath = (updated.linkPath as NSString).abbreviatingWithTildeInPath
                    self.statusBanner = updated.inShellPath
                        ? "Installed `mcpscope` CLI at \(shortPath)"
                        : "Installed `mcpscope` CLI at \(shortPath) (add ~/.local/bin to PATH)"
                }
                self.errorBanner = nil
            } catch {
                self.errorBanner = error.localizedDescription
            }
            self.cliLinkStatus = CLIRunner.cliLinkStatus(for: runner.binaryURL)
        }
    }

    func toggleOnboardSelection(id: String) {
        if selectedOnboardIDs.contains(id) {
            selectedOnboardIDs.remove(id)
        } else {
            selectedOnboardIDs.insert(id)
        }
    }

    func setAllSelectableOnboard(selected: Bool) {
        guard let plan = onboardPlan else { return }
        if selected {
            selectedOnboardIDs = Set(plan.candidates.filter {
                !$0.alreadyInCatalog && ($0.importable || (onboardVaultHeaders && $0.vaultImportable))
            }.map(\.id))
        } else {
            selectedOnboardIDs = []
        }
    }

    func setBackgroundService(enabled: Bool) {
        guard daemonManager.supportsLaunchAgent else { return }
        runExclusive { runner in
            do {
                if enabled {
                    try await self.daemonManager.stopForHandoff()
                    self.serviceStatus = try await runner.installService()
                } else {
                    self.serviceStatus = try await runner.uninstallService()
                }
                await self.daemonManager.ensureRunning(afterUninstall: !enabled)
                self.statusBanner = enabled ? "Background service installed" : "Background service removed"
                self.errorBanner = nil
            } catch {
                // Restore app management if installation failed before writing the plist.
                await self.daemonManager.ensureRunning()
                self.serviceStatus = try? await runner.serviceStatus()
                self.statusBanner = nil
                self.errorBanner = error.localizedDescription
            }
            do {
                self.snapshot = try await runner.status()
            } catch {
                self.errorBanner = self.errorBanner ?? error.localizedDescription
            }
        }
    }

    func requestGatewayStdio(repo: String, server: String, approved: Bool, commandPreview: String) {
        if approved {
            pendingStdioApproval = nil
            toggleServer(repo: repo, server: server, enabled: true, exposure: "gateway", approveStdio: false)
        } else {
            pendingStdioApproval = PendingStdioApproval(
                repoSlug: repo,
                serverName: server,
                commandPreview: commandPreview.isEmpty ? "(command unavailable)" : commandPreview
            )
        }
    }

    /// Shows the confirm panel. The action runs only after the user accepts it.
    func ask(_ title: String, _ message: String, button: String, action: @escaping () -> Void) {
        pendingConfirm = PendingConfirm(title: title, message: message, button: button, action: action)
    }

    func cancelConfirm() {
        pendingConfirm = nil
    }

    func acceptConfirm() {
        let action = pendingConfirm?.action
        pendingConfirm = nil
        action?()
    }

    func cancelStdioApproval() {
        pendingStdioApproval = nil
    }

    func confirmStdioApproval() {
        guard let pending = pendingStdioApproval else { return }
        toggleServer(repo: pending.repoSlug, server: pending.serverName, enabled: true,
                     exposure: "gateway", approveStdio: true)
    }

    func toggleServer(repo: String, server: String, enabled: Bool, exposure: String? = nil,
                      approveStdio: Bool = false) {
        runExclusive { runner in
            do {
                let res = try await runner.toggle(repo: repo, server: server, enabled: enabled,
                                                  exposure: exposure, approveStdio: approveStdio)
                self.pendingStdioApproval = nil
                let timing = res.appliesTo == "live" ? "applied live" : "applies to new sessions"
                let target = "\(res.repo)/\(res.server)"
                let state = res.enabled ? "ON" : "OFF"
                if res.exposure == "gateway" {
                    self.statusBanner = "\(target) \(state) (Gateway) — \(timing)"
                } else if exposure == "native" {
                    self.statusBanner = "\(target) promoted to Native (\(state)) — \(timing)"
                } else {
                    self.statusBanner = "\(target) \(state) — \(timing)"
                }
                self.errorBanner = nil
                self.snapshot = try await runner.status()
            } catch {
                self.errorBanner = error.localizedDescription
            }
        }
    }

    func setKillSwitch(server: String, killed: Bool) {
        runExclusive { runner in
            do {
                let res = try await runner.setKill(server: server, killed: killed)
                self.statusBanner = res.killed
                    ? "Kill switch ON for \(res.server) (0 tools immediately, zero git diff)"
                    : "Re-enabled \(res.server) in MCPScope daemon"
                self.errorBanner = nil
                self.snapshot = try await runner.status()
            } catch {
                self.errorBanner = error.localizedDescription
            }
        }
    }

    func loginServer(server: String) {
        runExclusive { runner in
            do {
                try await runner.loginBroker(server: server)
                self.statusBanner = "Browser OAuth started for \(server) — shared once across Claude, Codex, AGY & OpenCode"
                self.errorBanner = nil
                self.snapshot = try await runner.status()
            } catch {
                self.errorBanner = error.localizedDescription
            }
        }
    }

    func logoutServer(server: String) {
        runExclusive { runner in
            do {
                try await runner.logoutBroker(server: server)
                let vaulted = self.snapshot?.catalog.contains { $0.brokerID == server && $0.authTier == "vaulted_header" } == true
                self.statusBanner = vaulted ? "Cleared secret for \(server)" : "Signed out of \(server) (encrypted token & cache cleared)"
                self.errorBanner = nil
                self.snapshot = try await runner.status()
            } catch {
                self.errorBanner = error.localizedDescription
            }
        }
    }

    func clearCache(server: String? = nil) {
        runExclusive { runner in
            do {
                let res = try await runner.clearCache(server: server)
                self.statusBanner = "Cleared \(res.cleared) RAM cache entry(ies)"
                self.errorBanner = nil
                self.snapshot = try await runner.status()
            } catch {
                self.errorBanner = error.localizedDescription
            }
        }
    }

    func setTier2Cache(enabled: Bool) {
        runExclusive { runner in
            do {
                let st = try await runner.setTier2Cache(enabled: enabled)
                self.statusBanner = st.tier2Enabled
                    ? "Tier 2 read-only tools/call cache ON (auto-invalidated on writes)"
                    : "Tier 2 tools/call cache set to Shadow Telemetry only"
                self.errorBanner = nil
                self.snapshot = try await runner.status()
            } catch {
                self.errorBanner = error.localizedDescription
            }
        }
    }

    func loadGlobalInventory() {
        runExclusive { runner in
            do {
                let plan = try await runner.onboardPlan()
                self.onboardPlan = plan
                self.statusBanner = "Checked \(plan.sourcesScanned.count) global config(s): \(plan.candidates.count) server(s) found"
                self.errorBanner = nil
            } catch {
                self.onboardPlan = nil
                self.errorBanner = error.localizedDescription
            }
        }
    }

    func applyGlobalOnboard() {
        guard let plan = onboardPlan else { return }
        let eligible = Set(plan.candidates.filter {
            !$0.alreadyInCatalog && ($0.importable || (onboardVaultHeaders && $0.vaultImportable))
        }.map(\.id))
        let chosen = selectedOnboardIDs.intersection(eligible).sorted()
        guard !chosen.isEmpty else { return }
        runExclusive { runner in
            do {
                let res = try await runner.onboardApply(
                    planSHA: plan.planSHA256, servers: chosen,
                    vaultHeaders: self.onboardVaultHeaders, pruneGlobal: self.onboardPruneGlobal
                )
                if let backupID = res.backupID, !backupID.isEmpty {
                    self.lastBackupID = backupID
                }
                self.statusBanner = "Imported \(res.importedServers.count) server(s) (\(res.vaultedServers.count) vaulted)"
                self.errorBanner = nil
                self.onboardPlan = nil
                self.snapshot = try await runner.status()
                self.onboardPlan = try? await runner.onboardPlan()
            } catch {
                self.errorBanner = error.localizedDescription
            }
        }
    }

    func scanFolder(url: URL) {
        selectedTab = .scan
        confirmingAdoptRepoRoot = nil
        runExclusive { runner in
            do {
                let rep = try await runner.scan(rootPath: url.path)
                self.scanReport = rep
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
                self.scannedRepoAudits = audits
                self.statusBanner = "Scanned \(url.lastPathComponent): \(rep.configs.count) config(s) across \(max(uniqueRoots.count, audits.count)) repo(s)"
                self.errorBanner = nil
            } catch {
                self.errorBanner = error.localizedDescription
            }
        }
    }

    func migrateLegacyHome() {
        runExclusive { runner in
            do {
                let res = try await runner.migrateHome(dryRun: false)
                // Restart any owned daemon so it picks up the migrated home & vault,
                // and surface a clear warning if an external legacy daemon still holds :8787.
                let daemonWarning = await self.daemonManager.restartAfterMigration(using: runner)
                if self.daemonManager.supportsLaunchAgent {
                    self.serviceStatus = try? await runner.serviceStatus()
                }
                self.lastBackupID = res.backupID.flatMap { $0.isEmpty ? nil : $0 }
                var message = res.alreadyMigrated
                    ? "Legacy home already migrated"
                    : "Migrated \(res.migratedFiles.count) files and cleaned \(res.cleanedLegacyStubs.count) legacy stubs"
                if !res.skipped.isEmpty {
                    message += " • \(res.skipped.count) skipped"
                }
                if let daemonWarning, !daemonWarning.isEmpty {
                    self.errorBanner = daemonWarning
                } else {
                    self.errorBanner = nil
                }
                self.statusBanner = message
                self.snapshot = try await runner.status()
            } catch {
                self.errorBanner = error.localizedDescription
            }
        }
    }

    func adoptRepo(
        repoRoot: String,
        planSHA: String?,
        claudeLocalFallback: Bool = false,
        takeoverForeign: Bool,
        pruneGlobal: Bool,
        shadowOnly: Bool,
        confirm: [String]? = nil
    ) {
        runExclusive { runner in
            do {
                if confirm == nil {
                    let plan = try await runner.adopt(
                        repoPath: repoRoot,
                        planSHA: planSHA,
                        claudeLocalFallback: claudeLocalFallback,
                        takeoverForeign: takeoverForeign,
                        pruneGlobal: pruneGlobal,
                        shadowOnly: shadowOnly,
                        dryRun: true
                    )
                    if let risks = plan.risks, !risks.isEmpty {
                        self.ask("Continue with \(URL(fileURLWithPath: repoRoot).lastPathComponent)?",
                                 risks.map(\.message).joined(separator: "\n\n"),
                                 button: shadowOnly ? "Track Only" : "Adopt with Backup") {
                            self.adoptRepo(repoRoot: repoRoot, planSHA: planSHA,
                                           claudeLocalFallback: claudeLocalFallback,
                                           takeoverForeign: takeoverForeign, pruneGlobal: pruneGlobal,
                                           shadowOnly: shadowOnly, confirm: risks.map(\.code))
                        }
                        return
                    }
                }
                let res = try await runner.adopt(
                    repoPath: repoRoot,
                    planSHA: planSHA,
                    claudeLocalFallback: claudeLocalFallback,
                    takeoverForeign: takeoverForeign,
                    pruneGlobal: pruneGlobal,
                    shadowOnly: shadowOnly,
                    confirm: confirm ?? []
                )
                self.confirmingAdoptRepoRoot = nil
                if let bid = res.backupID, !bid.isEmpty {
                    self.lastBackupID = bid
                }
                if res.mode == "track_only" {
                    self.statusBanner = "Tracking \(res.slug) read-only (0 repo files changed)"
                } else {
                    var msg = "Adopted \(res.slug): \(res.adoptedServers.count) server(s) routed via MCPScope"
                    if let preserved = res.preservedDirect, !preserved.isEmpty {
                        msg += " • \(preserved.count) local/direct preserved"
                    }
                    self.statusBanner = msg
                }
                self.errorBanner = nil
                self.snapshot = try await runner.status()
                self.selectedTab = .repos
            } catch {
                let message = error.localizedDescription
                // A stale plan can never succeed on retry. Show the current state
                // and let the user review it before confirming again.
                if message.contains("--plan-sha mismatch"),
                   let fresh = try? await runner.audit(repoPath: repoRoot), let current = fresh.repos.first {
                    self.scannedRepoAudits[repoRoot] = current
                    self.errorBanner = "MCP configs changed after the scan. This card now shows the current state. Review it, then confirm again."
                } else {
                    self.errorBanner = message
                }
            }
        }
    }

    func restoreLastBackup() {
        guard let bid = lastBackupID else { return }
        runExclusive { runner in
            do {
                let res = try await runner.restore(backupID: bid)
                self.statusBanner = "Restored backup \(res.backupID) (\(res.restoredItems.count) restored, \(res.removedPaths.count) removed)"
                self.lastBackupID = nil
                self.errorBanner = nil
                if self.onboardPlan != nil {
                    self.onboardPlan = try? await runner.onboardPlan()
                }
                self.snapshot = try await runner.status()
            } catch {
                self.errorBanner = error.localizedDescription
            }
        }
    }

    func verifyProxy(repo: String, server: String, killTest: Bool) {
        let key = "\(repo)/\(server)"
        runExclusive { runner in
            do {
                let rep = try await runner.verify(repo: repo, server: server, killTest: killTest)
                self.verifyResults[key] = rep
                if rep.ok {
                    let tools = rep.liveProbe?.upstreamToolCount ?? 0
                    let ms = rep.liveProbe?.latencyMS ?? 0
                    self.statusBanner = "\(rep.verdict): \(key) via mcpscope (\(tools) tools, \(ms)ms)"
                    self.errorBanner = nil
                } else {
                    self.errorBanner = rep.failures.first ?? "Verification failed for \(key)"
                }
                self.snapshot = try await runner.status()
            } catch {
                self.errorBanner = error.localizedDescription
            }
        }
    }

    func removeRepo(slug: String, clean: Bool) {
        runExclusive { runner in
            do {
                try await runner.removeRepo(slug: slug, clean: clean)
                self.statusBanner = clean ? "Removed \(slug) and cleaned mcpscope stubs" : "Removed \(slug) from manifest"
                self.errorBanner = nil
                self.snapshot = try await runner.status()
            } catch {
                self.errorBanner = error.localizedDescription
            }
        }
    }

    func runDoctor() {
        runExclusive { runner in
            do {
                self.doctorReport = try await runner.doctor()
                self.errorBanner = nil
            } catch {
                self.errorBanner = error.localizedDescription
            }
        }
    }

    func renderAll() {
        runExclusive { runner in
            do {
                try await runner.renderAll()
                self.statusBanner = "Rendered all managed repos & linked worktrees"
                self.errorBanner = nil
                self.snapshot = try await runner.status()
                self.doctorReport = try await runner.doctor()
            } catch {
                self.errorBanner = error.localizedDescription
            }
        }
    }
}
