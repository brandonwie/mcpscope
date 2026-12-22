import AppKit
import MCPScopeCore
import SwiftUI

struct MenuView: View {
    @ObservedObject var model: MenuModel
    let onPickWorkspaceFolder: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            headerBar

            Picker("", selection: $model.selectedTab) {
                ForEach(PanelTab.allCases) { tab in
                    Text(tab.rawValue).tag(tab)
                }
            }
            .pickerStyle(.segmented)
            .labelsHidden()
            .onChange(of: model.selectedTab) { _, tab in
                if tab == .doctor {
                    model.runDoctor()
                }
            }

            if let err = model.errorBanner {
                bannerView(text: err, tint: .red, symbol: "exclamationmark.triangle.fill", showRestore: model.lastBackupID != nil)
            } else if let msg = model.statusBanner {
                bannerView(text: msg, tint: .accentColor, symbol: "info.circle.fill", showRestore: model.lastBackupID != nil)
            }

            if let pending = model.pendingConfirm {
                confirmCard(pending)
            }

            ScrollView {
                VStack(alignment: .leading, spacing: 10) {
                    switch model.selectedTab {
                    case .repos:
                        reposSection
                    case .accounts:
                        accountsAndCacheSection
                    case .scan:
                        scanSection
                    case .doctor:
                        doctorSection
                    }
                }
                .padding(.vertical, 2)
            }
            .frame(maxHeight: 380)

            Divider()
            footerBar
        }
        .padding(12)
        .frame(width: 440)
    }

    private func confirmCard(_ pending: PendingConfirm) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 5) {
                Image(systemName: "exclamationmark.triangle.fill")
                    .foregroundStyle(.orange)
                Text(pending.title)
                    .font(.caption.weight(.semibold))
            }
            Text(pending.message)
                .font(.caption)
                .fixedSize(horizontal: false, vertical: true)
            HStack(spacing: 6) {
                Spacer()
                Button("Cancel", action: model.cancelConfirm)
                    .buttonStyle(.bordered)
                    .keyboardShortcut(.cancelAction)
                Button(pending.button, role: .destructive, action: model.acceptConfirm)
                    .buttonStyle(.bordered)
                    .disabled(model.busy)
            }
            .controlSize(.small)
        }
        .padding(8)
        .background(Color.orange.opacity(0.12), in: RoundedRectangle(cornerRadius: 8))
    }

    private func askSignOut(_ server: String) {
        model.ask("Sign out of \(server)?",
                  "This deletes the stored token. Every repo and agent on this Mac loses \(server) until you sign in again.",
                  button: "Sign Out") { model.logoutServer(server: server) }
    }

    private var headerBar: some View {
        HStack(spacing: 8) {
            Text("MCPScope")
                .font(.headline)
            daemonBadge
            if let cache = model.snapshot?.cache {
                Text("Cache: \(cache.hits) hit\(cache.hits == 1 ? "" : "s")")
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 2)
                    .background(.quaternary.opacity(0.6), in: Capsule())
            }
            Spacer()
            if model.busy {
                ProgressView()
                    .controlSize(.small)
            }
            Button {
                model.refresh(clearErrors: true, includeDoctor: model.selectedTab == .doctor)
            } label: {
                Image(systemName: "arrow.clockwise")
            }
            .buttonStyle(.borderless)
            .disabled(model.busy)
            .help("Refresh status")
        }
    }

    @ViewBuilder
    private var daemonBadge: some View {
        if let snap = model.snapshot {
            let ok = snap.brokerReachable
            HStack(spacing: 4) {
                Circle()
                    .fill(ok ? Color.green : Color.orange)
                    .frame(width: 7, height: 7)
                Text(ok ? "daemon (\(snap.brokerTransport))" : "daemon offline")
                    .font(.caption2)
                    .foregroundStyle(.secondary)
            }
            .padding(.horizontal, 7)
            .padding(.vertical, 3)
            .background(.quaternary.opacity(0.6), in: Capsule())
        }
    }

    private func bannerView(text: String, tint: Color, symbol: String, showRestore: Bool) -> some View {
        HStack(alignment: .top, spacing: 6) {
            Image(systemName: symbol)
                .foregroundStyle(tint)
                .font(.caption)
            Text(text)
                .font(.caption)
                .foregroundStyle(.primary)
                .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
            if showRestore {
                Button("Undo…") {
                    model.ask("Restore backup \(model.lastBackupID ?? "")?",
                              "This puts back the files as they were before the last change. Edits made to those files since then are lost.",
                              button: "Restore", action: model.restoreLastBackup)
                }
                .buttonStyle(.bordered)
                .controlSize(.mini)
                .disabled(model.busy)
            }
            Button {
                model.dismissBanners()
            } label: {
                Image(systemName: "xmark")
                    .font(.caption2)
            }
            .buttonStyle(.borderless)
        }
        .padding(8)
        .background(tint.opacity(0.12), in: RoundedRectangle(cornerRadius: 8))
    }

    @ViewBuilder
    private var reposSection: some View {
        if let snap = model.snapshot {
            if snap.repos.isEmpty {
                firstRunGuide(snapshot: snap)
            } else {
                ForEach(snap.repos) { repo in
                    repoCard(repo: repo, catalog: snap.catalog)
                }
            }
        } else {
            Text("Starting standalone MCPScope daemon…")
                .font(.caption)
                .foregroundStyle(.secondary)
        }
    }

    @ViewBuilder
    private func firstRunGuide(snapshot: StatusSnapshot) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Text("Get Started with MCPScope")
                .font(.subheadline.weight(.semibold))
            Text("Keep all your MCP definitions in \(storePath), then attach them per repository with live mid-session switching.")
                .font(.caption)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)

            if snapshot.hasLegacyHome == true {
                HStack {
                    VStack(alignment: .leading, spacing: 2) {
                        Text("Legacy MCPScope home found")
                            .font(.caption.weight(.semibold))
                        Text("Migrate ~/.config/mcpscope and vault into \(storePath) with SHA-256 backup.")
                            .font(.caption2)
                            .foregroundStyle(.secondary)
                    }
                    Spacer()
                    Button("Migrate Now") {
                        model.migrateLegacyHome()
                    }
                    .buttonStyle(.borderedProminent)
                    .controlSize(.small)
                    .disabled(model.busy)
                }
                .padding(8)
                .background(Color.accentColor.opacity(0.1), in: RoundedRectangle(cornerRadius: 8))
            }

            VStack(alignment: .leading, spacing: 6) {
                HStack {
                    Label("1. Import Global MCP Setups (Zero-TCC)", systemImage: "tray.and.arrow.down")
                        .font(.caption.weight(.semibold))
                    Spacer()
                    Button(model.onboardPlan == nil ? "Check Global" : "Review & Import…") {
                        model.selectedTab = .scan
                        if model.onboardPlan == nil {
                            model.loadGlobalInventory()
                        }
                    }
                    .buttonStyle(.borderedProminent)
                    .controlSize(.mini)
                    .disabled(model.busy)
                }
                if let plan = model.onboardPlan {
                    let available = plan.candidates.filter { !$0.alreadyInCatalog && ($0.importable || $0.vaultImportable) }.count
                    Text("Found \(plan.candidates.count) server(s) across \(plan.sourcesScanned.count) global config(s) (\(available) ready to review).")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                } else {
                    Text("Inspect Claude, Codex, AGY, Cursor & VS Code global configs read-only without macOS folder prompts.")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                }
            }
            .padding(8)
            .background(.quaternary.opacity(0.35), in: RoundedRectangle(cornerRadius: 8))

            VStack(alignment: .leading, spacing: 6) {
                HStack {
                    Label("2. Connect a Repository", systemImage: "folder.badge.plus")
                        .font(.caption.weight(.semibold))
                    Spacer()
                    Button("Scan Workspace Folder…", action: onPickWorkspaceFolder)
                        .buttonStyle(.bordered)
                        .controlSize(.mini)
                        .disabled(model.busy)
                }
                Text("Audits existing repo configs and writes tiny git-excluded files with automatic SHA-256 backup.")
                    .font(.caption2)
                    .foregroundStyle(.secondary)
            }
            .padding(8)
            .background(.quaternary.opacity(0.35), in: RoundedRectangle(cornerRadius: 8))

            if let cli = model.cliLinkStatus, !cli.installed && !cli.conflict {
                HStack {
                    VStack(alignment: .leading, spacing: 2) {
                        Label("3. Install `mcpscope` CLI (optional)", systemImage: "terminal")
                            .font(.caption.weight(.semibold))
                        Text("Links \((cli.linkPath as NSString).abbreviatingWithTildeInPath) without sudo.")
                            .font(.caption2)
                            .foregroundStyle(.secondary)
                    }
                    Spacer()
                    Button("Install CLI") {
                        model.toggleCLILink()
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.mini)
                    .disabled(model.busy)
                }
                .padding(8)
                .background(.quaternary.opacity(0.35), in: RoundedRectangle(cornerRadius: 8))
            }
        }
        .padding(.vertical, 4)
    }

    private func repoCard(repo: RepoRow, catalog: [CatalogServerRow]) -> some View {
        let isTrackOnly = repo.trackOnly ?? repo.vendors.isEmpty
        let attached = Set(repo.servers.map(\.name))
        let unattached = catalog.filter { !attached.contains($0.name) }

        return VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 6) {
                VStack(alignment: .leading, spacing: 2) {
                    HStack(spacing: 5) {
                        Text(repo.slug)
                            .font(.subheadline.weight(.semibold))
                        if isTrackOnly {
                            Text("Track Only")
                                .font(.system(size: 9, weight: .semibold))
                                .padding(.horizontal, 5)
                                .padding(.vertical, 1)
                                .background(Color.blue.opacity(0.18), in: Capsule())
                        } else if repo.isGatewayEnabled {
                            gatewayBadge
                        }
                    }
                    Text(repo.path)
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                        .truncationMode(.middle)
                }
                Spacer()
                HStack(spacing: 3) {
                    ForEach(repo.vendors, id: \.self) { v in
                        Text(v)
                            .font(.system(size: 10, weight: .medium))
                            .padding(.horizontal, 5)
                            .padding(.vertical, 2)
                            .background(.quaternary, in: Capsule())
                    }
                }
                if !isTrackOnly && !unattached.isEmpty {
                    Menu {
                        ForEach(unattached) { srv in
                            if repo.isGatewayEnabled && srv.transport == "stdio" {
                                Button(srv.allowDaemonStdio == true
                                    ? "Add \(srv.name) live (Gateway)"
                                    : "Add \(srv.name) live (Gateway • approve exec…)") {
                                    model.requestGatewayStdio(
                                        repo: repo.slug,
                                        server: srv.name,
                                        approved: srv.allowDaemonStdio == true,
                                        commandPreview: srv.commandPreview
                                    )
                                }
                                Button(nativeAddLabel(for: srv)) {
                                    model.toggleServer(repo: repo.slug, server: srv.name, enabled: true, exposure: "native")
                                }
                            } else if repo.isGatewayEnabled && srv.transport == "http" && srv.isDaemonProxied {
                                Button("Add \(srv.name) live (Gateway)") {
                                    model.toggleServer(repo: repo.slug, server: srv.name, enabled: true, exposure: "gateway")
                                }
                                Button("Add \(srv.name) (Native, next session)") {
                                    model.toggleServer(repo: repo.slug, server: srv.name, enabled: true, exposure: "native")
                                }
                            } else {
                                Button("Enable \(srv.name)") {
                                    model.toggleServer(repo: repo.slug, server: srv.name, enabled: true)
                                }
                            }
                        }
                    } label: {
                        Image(systemName: "plus.circle")
                    }
                    .menuStyle(.borderlessButton)
                    .frame(width: 20)
                    .disabled(model.busy)
                }
                Menu {
                    Button("Remove from manifest…") {
                        model.ask("Remove \(repo.slug) from MCPScope?",
                                  isTrackOnly
                                      ? "MCPScope forgets this repo. No file in the repo changes."
                                      : "The config files stay in the repo, but their MCPScope servers stop working until you add the repo again.",
                                  button: "Remove") { model.removeRepo(slug: repo.slug, clean: false) }
                    }
                    if !isTrackOnly {
                        Button("Remove & clean mcpscope stubs…", role: .destructive) {
                            model.ask("Remove \(repo.slug) and its MCPScope files?",
                                      "MCPScope deletes the entries it wrote in this repo and its worktrees. Direct entries that it replaced do not come back. To get those, restore the backup instead.",
                                      button: "Remove & Clean") { model.removeRepo(slug: repo.slug, clean: true) }
                        }
                    }
                } label: {
                    Image(systemName: "ellipsis.circle")
                }
                .menuStyle(.borderlessButton)
                .frame(width: 20)
                .disabled(model.busy)
            }

            if isTrackOnly {
                Text("Tracking read-only — MCPScope does not modify this repo's stubs.")
                    .font(.caption2)
                    .foregroundStyle(.secondary)
            }

            if let pending = model.pendingStdioApproval, pending.repoSlug == repo.slug {
                stdioApprovalCard(pending: pending)
            }

            if repo.servers.isEmpty {
                Text("No MCP servers attached to this repo.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            } else {
                ForEach(repo.servers) { srv in
                    repoServerRow(repoSlug: repo.slug, isTrackOnly: isTrackOnly,
                                  gatewayEnabled: repo.isGatewayEnabled, server: srv)
                }
            }
        }
        .padding(9)
        .background(.quaternary.opacity(0.35), in: RoundedRectangle(cornerRadius: 10))
    }

    private func nativeAddLabel(for srv: CatalogServerRow) -> String {
        switch srv.effectiveStdioMode {
        case "direct":
            return "Add \(srv.name) (Direct, next session)"
        case "daemon_managed":
            return "Add \(srv.name) (Daemon-Managed, next session)"
        default:
            return "Add \(srv.name) (Live Shim, next session)"
        }
    }

    private func stdioApprovalCard(pending: PendingStdioApproval) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 5) {
                Image(systemName: "terminal.fill")
                    .foregroundStyle(.orange)
                    .font(.caption)
                Text("Approve daemon execution for \(pending.serverName)?")
                    .font(.caption.weight(.semibold))
            }
            Text("The local MCPScope daemon will spawn this command inside \(pending.repoSlug)'s worktree so Gateway sessions can call it live:")
                .font(.caption2)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
            Text(pending.commandPreview)
                .font(.system(.caption2, design: .monospaced))
                .padding(6)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(.background.opacity(0.8), in: RoundedRectangle(cornerRadius: 6))
                .textSelection(.enabled)
            HStack(spacing: 6) {
                Spacer()
                Button("Cancel") {
                    model.cancelStdioApproval()
                }
                .buttonStyle(.bordered)
                .controlSize(.mini)
                .disabled(model.busy)
                Button("Approve & Add Live") {
                    model.confirmStdioApproval()
                }
                .buttonStyle(.borderedProminent)
                .controlSize(.mini)
                .disabled(model.busy)
            }
        }
        .padding(8)
        .background(Color.orange.opacity(0.1), in: RoundedRectangle(cornerRadius: 8))
    }

    private var gatewayBadge: some View {
        Text("Gateway")
            .font(.system(size: 9, weight: .semibold))
            .padding(.horizontal, 5)
            .padding(.vertical, 1)
            .background(Color.indigo.opacity(0.14), in: Capsule())
            .fixedSize()
    }

    private func exposureMenu(repoSlug: String, server: RepoServerRow) -> some View {
        Menu {
            if server.isGateway {
                Button("Promote to Native") {
                    model.toggleServer(repo: repoSlug, server: server.name, enabled: server.enabled, exposure: "native")
                }
            } else if server.transport == "stdio" {
                let approved = server.allowDaemonStdio == true
                Button(approved
                    ? (server.enabled ? "Switch to Gateway (Live)" : "Enable & Switch to Gateway (Live)")
                    : (server.enabled ? "Switch to Gateway (Approve exec…)" : "Enable & Switch to Gateway (Approve exec…)")) {
                    model.requestGatewayStdio(
                        repo: repoSlug,
                        server: server.name,
                        approved: approved,
                        commandPreview: server.commandPreview
                    )
                }
            } else {
                Button(server.enabled ? "Switch to Gateway (Live)" : "Enable & Switch to Gateway (Live)") {
                    model.toggleServer(repo: repoSlug, server: server.name, enabled: true, exposure: "gateway")
                }
            }
        } label: {
            Label("Change server mode", systemImage: "arrow.left.arrow.right")
                .labelStyle(.iconOnly)
        }
        .menuStyle(.borderlessButton)
        .menuIndicator(.hidden)
        .controlSize(.mini)
        .fixedSize()
        .help(server.isGateway
            ? "Switch to Plane A native tools on next session"
            : "Activate immediately in live sessions (including Codex) via Plane B gateway")
        .disabled(model.busy)
    }

    private func repoServerRow(repoSlug: String, isTrackOnly: Bool, gatewayEnabled: Bool, server: RepoServerRow) -> some View {
        let verifyKey = "\(repoSlug)/\(server.name)"
        let vrep = model.verifyResults[verifyKey]

        return VStack(alignment: .leading, spacing: 3) {
            HStack(spacing: 6) {
                VStack(alignment: .leading, spacing: 1) {
                    HStack(spacing: 5) {
                        Text(server.name)
                            .font(.callout)
                        if server.isGateway {
                            gatewayBadge
                        }
                        if server.killed {
                            Text("KILLED")
                                .font(.system(size: 9, weight: .bold))
                                .foregroundStyle(.white)
                                .padding(.horizontal, 4)
                                .padding(.vertical, 1)
                                .background(Color.red, in: Capsule())
                        } else if server.authTier == "vendor_managed" {
                            Text("vendor-auth")
                                .font(.system(size: 9))
                                .foregroundStyle(.secondary)
                        }
                    }
                    Text(subtitleFor(server))
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                }
                Spacer()
                if server.isDaemonProxied ||
                    (server.transport == "stdio" && (server.isGateway || server.effectiveStdioMode == "daemon_managed") && server.allowDaemonStdio == true) {
                    Menu {
                        Button("Verify Proxy Route") {
                            model.verifyProxy(repo: repoSlug, server: server.name, killTest: false)
                        }
                        Button("Verify + Kill-Switch Falsification") {
                            model.verifyProxy(repo: repoSlug, server: server.name, killTest: true)
                        }
                    } label: {
                        Text("Verify")
                            .font(.caption2)
                    }
                    .menuStyle(.borderedButton)
                    .controlSize(.mini)
                    .disabled(model.busy)
                }
                if server.isDaemonProxied || server.killed ||
                    (server.transport == "stdio" && (server.isGateway || server.effectiveStdioMode != "direct")) {
                    Button(server.killed ? "Resume" : "Kill") {
                        model.setKillSwitch(server: server.brokerID ?? server.name, killed: !server.killed)
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.mini)
                    .tint(server.killed ? .green : .red)
                    .disabled(model.busy)
                }
                if !isTrackOnly {
                    if (gatewayEnabled || server.isGateway) &&
                        (server.transport == "stdio" || (server.transport == "http" && server.isDaemonProxied)) {
                        exposureMenu(repoSlug: repoSlug, server: server)
                    }
                    Toggle("", isOn: Binding(
                        get: { server.enabled },
                        set: { model.toggleServer(repo: repoSlug, server: server.name, enabled: $0) }
                    ))
                    .toggleStyle(.switch)
                    .controlSize(.mini)
                    .labelsHidden()
                    .disabled(model.busy)
                }
            }
            if let vrep {
                HStack(spacing: 5) {
                    Image(systemName: vrep.ok ? "checkmark.seal.fill" : "xmark.octagon.fill")
                        .foregroundStyle(vrep.ok ? .green : .red)
                        .font(.caption2)
                    if vrep.ok {
                        let tools = vrep.liveProbe?.upstreamToolCount ?? 0
                        let ms = vrep.liveProbe?.latencyMS ?? 0
                        Text("\(vrep.verdict) • \(tools) tools • \(ms)ms")
                            .font(.caption2)
                            .foregroundStyle(.green)
                    } else {
                        Text(vrep.failures.first ?? "Verification failed")
                            .font(.caption2)
                            .foregroundStyle(.red)
                    }
                }
            }
        }
    }

    private func subtitleFor(_ server: RepoServerRow) -> String {
        if server.transport == "stdio" {
            if server.isGateway { return "stdio (daemon gateway • live)" }
            switch server.effectiveStdioMode {
            case "direct": return "stdio (direct • applies next session)"
            case "daemon_managed": return "stdio (daemon-managed • live)"
            default: return "stdio (live shim • exact CWD)"
            }
        }
        if server.authTier == "vaulted_header" {
            return "vaulted header • \(server.oauthStatus ?? "unknown")"
        }
        if server.authTier == "vendor_managed" {
            return "vendor-managed OAuth (stays direct)"
        }
        let oauth = server.oauthStatus ?? "unknown"
        return "proxy • \(oauth)"
    }

    @ViewBuilder
    private var accountsAndCacheSection: some View {
        if let snap = model.snapshot {
            if let cache = snap.cache {
                VStack(alignment: .leading, spacing: 6) {
                    HStack {
                        Label("RAM Response Cache", systemImage: "bolt.shield.fill")
                            .font(.caption.weight(.semibold))
                        Spacer()
                        Button("Clear Cache") {
                            model.clearCache()
                        }
                        .buttonStyle(.bordered)
                        .controlSize(.mini)
                        .disabled(model.busy)
                    }
                    HStack(spacing: 12) {
                        Text("Hits: \(cache.hits)")
                        Text("Coalesced: \(cache.coalesced)")
                        Text("Shadow: \(cache.shadowHits)")
                        Text("Saved: \(formatBytes(cache.bytesSaved))")
                    }
                    .font(.caption2)
                    .foregroundStyle(.secondary)

                    Toggle(isOn: Binding(
                        get: { cache.tier2Enabled },
                        set: { model.setTier2Cache(enabled: $0) }
                    )) {
                        Text("Cache read-only tools/call (auto-clears on writes)")
                            .font(.caption2)
                    }
                    .toggleStyle(.switch)
                    .controlSize(.mini)
                    .disabled(model.busy)
                }
                .padding(8)
                .background(.quaternary.opacity(0.35), in: RoundedRectangle(cornerRadius: 8))
            }

            HStack {
                Text("Store: \(storePath)")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(storePath)
                Spacer()
                if snap.hasLegacyHome == true {
                    Button("Migrate Legacy Home") {
                        model.migrateLegacyHome()
                    }
                    .controlSize(.mini)
                    .disabled(model.busy)
                }
            }

            if let cli = model.cliLinkStatus {
                HStack {
                    Text("CLI: \(cli.installed ? (cli.linkPath as NSString).abbreviatingWithTildeInPath : "not linked")")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                        .truncationMode(.middle)
                        .help(cli.installed ? cli.linkPath : "Symlinks \((cli.linkPath as NSString).abbreviatingWithTildeInPath) -> \(cli.targetPath)")
                    Spacer()
                    if cli.conflict {
                        Text("path occupied")
                            .font(.caption2)
                            .foregroundStyle(.orange)
                    } else {
                        Button(cli.installed ? "Unlink CLI" : "Install CLI") {
                            model.toggleCLILink()
                        }
                        .buttonStyle(.bordered)
                        .controlSize(.mini)
                        .disabled(model.busy)
                    }
                }
            }

            if let service = model.serviceStatus {
                HStack {
                    Toggle("Keep daemon alive when app quits", isOn: Binding(
                        get: { service.installed },
                        set: { model.setBackgroundService(enabled: $0) }
                    ))
                    .toggleStyle(.switch)
                    .controlSize(.mini)
                    .disabled(model.busy)
                    .help("Changing the background service (LaunchAgent) restarts the daemon.")
                    Spacer()
                    Text(service.loaded ? "Loaded" : service.installed ? "Not loaded" : "App-managed")
                        .foregroundStyle(.secondary)
                }
                .font(.caption)
            }

            Text("Sign in once per remote account — shared across Claude, Codex, AGY & OpenCode.")
                .font(.caption)
                .foregroundStyle(.secondary)

            ForEach(snap.catalog) { srv in
                HStack(spacing: 8) {
                    Circle()
                        .fill(statusColor(for: srv))
                        .frame(width: 8, height: 8)
                    VStack(alignment: .leading, spacing: 2) {
                        HStack(spacing: 5) {
                            Text(srv.name)
                                .font(.callout.weight(.medium))
                            Text(srv.authTier)
                                .font(.caption2)
                                .foregroundStyle(.secondary)
                            if let tc = srv.toolCount, tc > 0 {
                                Text("\(tc) tools")
                                    .font(.caption2)
                                    .foregroundStyle(.green)
                            }
                        }
                        Text(srv.url ?? "local stdio")
                            .font(.caption2)
                            .foregroundStyle(.secondary)
                            .lineLimit(1)
                            .truncationMode(.middle)
                    }
                    Spacer()
                    if srv.authTier == "vaulted_header" {
                        if srv.oauthStatus == "vaulted_header", let bid = srv.brokerID {
                            Button("Clear Secret…") {
                                model.ask("Clear the secret for \(srv.name)?",
                                          "This deletes the stored header. Every repo and agent on this Mac loses \(srv.name) until you enter it again.",
                                          button: "Clear Secret") { model.logoutServer(server: bid) }
                            }
                            .buttonStyle(.bordered)
                            .controlSize(.mini)
                            .disabled(model.busy)
                        } else if srv.oauthStatus == "header_missing" {
                            Text("vault key missing")
                                .font(.caption2)
                                .foregroundStyle(.orange)
                                .help("Run: mcpscope vault set-header \(srv.name) <HeaderName> --value-stdin")
                        } else {
                            Text(srv.oauthStatus ?? "vaulted")
                                .font(.caption2)
                                .foregroundStyle(.secondary)
                        }
                    } else if srv.isDaemonProxied, let bid = srv.brokerID {
                        if srv.oauthStatus == "authenticated" {
                            Button("Sign Out…") {
                                askSignOut(bid)
                            }
                            .buttonStyle(.bordered)
                            .controlSize(.mini)
                            .disabled(model.busy)
                        } else {
                            Button("Sign In") {
                                model.loginServer(server: bid)
                            }
                            .buttonStyle(.borderedProminent)
                            .controlSize(.mini)
                            .disabled(!snap.brokerReachable || model.busy)
                        }
                    }
                }
                .padding(8)
                .background(.quaternary.opacity(0.35), in: RoundedRectangle(cornerRadius: 8))
            }
        }
    }

    private var storePath: String {
        let path = model.snapshot?.homeDir ?? "~/.mcpscope"
        return (path as NSString).abbreviatingWithTildeInPath
    }

    private func statusColor(for srv: CatalogServerRow) -> Color {
        if srv.killed { return .red }
        if srv.authTier == "vaulted_header" {
            return srv.oauthStatus == "vaulted_header" ? .green : .orange
        }
        if srv.transport == "stdio" { return .blue }
        if srv.oauthStatus == "authenticated" || srv.brokerAlive { return .green }
        if srv.authTier == "vendor_managed" { return .purple }
        return .orange
    }

    private var globalSetupsCard: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text("Global Setups (Zero-TCC)")
                    .font(.callout.weight(.semibold))
                Spacer()
                Button("Check Global", action: model.loadGlobalInventory)
                    .buttonStyle(.bordered)
                    .controlSize(.mini)
                    .disabled(model.busy)
            }

            if let plan = model.onboardPlan {
                let selectable = plan.candidates.filter {
                    !$0.alreadyInCatalog && ($0.importable || (model.onboardVaultHeaders && $0.vaultImportable))
                }
                let selected = selectable.filter { model.selectedOnboardIDs.contains($0.id) }
                let selectedCount = selected.count
                let hasPrunableSelected = selected.contains { cand in
                    (cand.suggestedAuthTier == "broker" || cand.suggestedAuthTier == "vaulted_header") &&
                    cand.sources.contains { ["claude", "codex", "agy"].contains($0.vendor) }
                }
                HStack {
                    Text("\(plan.sourcesScanned.count) source(s) • \(plan.candidates.count) server(s)")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                    Spacer()
                    if selectable.count > 1 {
                        Button(selectedCount == selectable.count ? "Select None" : "Select All") {
                            model.setAllSelectableOnboard(selected: selectedCount != selectable.count)
                        }
                        .buttonStyle(.borderless)
                        .font(.caption2)
                        .disabled(model.busy)
                    }
                }

                ForEach(plan.candidates) { candidate in
                    onboardCandidateRow(
                        candidate,
                        selectable: !candidate.alreadyInCatalog && (candidate.importable || (model.onboardVaultHeaders && candidate.vaultImportable))
                    )
                }

                if let hints = plan.projectHints, !hints.isEmpty {
                    Text("\(hints.count) project hint(s) detected in global configs")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                }
                if let warnings = plan.warnings, !warnings.isEmpty {
                    ForEach(warnings.prefix(3), id: \.self) { w in
                        Text("⚠ \(w)")
                            .font(.caption2)
                            .foregroundStyle(.orange)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                }

                if plan.candidates.contains(where: { !$0.alreadyInCatalog && $0.vaultImportable }) {
                    Toggle("Vault inline HTTP API-key headers (AES-256-GCM)", isOn: $model.onboardVaultHeaders)
                        .controlSize(.small)
                        .disabled(model.busy)
                }
                if !selectable.isEmpty {
                    if hasPrunableSelected {
                        Toggle("Prune selected entries from global configs (backed up)", isOn: $model.onboardPruneGlobal)
                            .controlSize(.small)
                            .disabled(model.busy)
                    }
                    Button(selectedCount > 0 ? "Import \(selectedCount) Selected to \(storePath)" : "Select servers to import", action: importSelectedGlobals)
                        .buttonStyle(.borderedProminent)
                        .controlSize(.mini)
                        .disabled(model.busy || selectedCount == 0)
                }
            }
        }
        .font(.caption)
        .padding(8)
        .background(.quaternary.opacity(0.35), in: RoundedRectangle(cornerRadius: 8))
    }

    private func importSelectedGlobals() {
        guard model.onboardPruneGlobal else {
            model.applyGlobalOnboard()
            return
        }
        model.ask("Import and remove from global configs?",
                  "This removes the selected servers from your global configs after a backup. Every repo that MCPScope does not manage loses them.",
                  button: "Import & Prune", action: model.applyGlobalOnboard)
    }

    private func onboardCandidateRow(_ candidate: OnboardCandidate, selectable: Bool) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            HStack(spacing: 4) {
                if selectable {
                    Button {
                        model.toggleOnboardSelection(id: candidate.id)
                    } label: {
                        Image(systemName: model.selectedOnboardIDs.contains(candidate.id) ? "checkmark.square.fill" : "square")
                            .foregroundStyle(model.selectedOnboardIDs.contains(candidate.id) ? Color.accentColor : Color.secondary)
                    }
                    .buttonStyle(.borderless)
                    .disabled(model.busy)
                }
                Text(candidate.name)
                    .font(.caption.weight(.medium))
                    .lineLimit(1)
                    .truncationMode(.middle)
                Text(candidate.suggestedAuthTier)
                    .padding(.horizontal, 5)
                    .background(.quaternary, in: Capsule())
                Spacer(minLength: 0)
                ForEach(Set(candidate.sources.map(\.vendor)).sorted(), id: \.self) { vendor in
                    Text(vendor)
                        .padding(.horizontal, 5)
                        .background(Color.blue.opacity(0.12), in: Capsule())
                }
                if candidate.alreadyInCatalog {
                    Text("in catalog")
                        .padding(.horizontal, 5)
                        .background(Color.green.opacity(0.12), in: Capsule())
                }
            }
            if !candidate.alreadyInCatalog, let reason = candidate.skipReason, !reason.isEmpty {
                Text(reason)
                    .foregroundStyle(.secondary)
            }
        }
        .font(.caption2)
    }

    @ViewBuilder
    private var scanSection: some View {
        globalSetupsCard
        Divider()

        HStack {
            Text("Read-only discovery + migration audit (never runs commands).")
                .font(.caption)
                .foregroundStyle(.secondary)
            Spacer()
            Button("Choose Folder…", action: onPickWorkspaceFolder)
                .buttonStyle(.borderedProminent)
                .controlSize(.small)
                .disabled(model.busy)
        }

        if let rep = model.scanReport {
            let repoConfigs = rep.configs.filter { !$0.repoRoot.isEmpty }
            let grouped = Dictionary(grouping: repoConfigs, by: \.repoRoot)
            let repoRoots = grouped.keys.sorted()

            Text("Found \(repoConfigs.count) config(s) across \(repoRoots.count) repo(s) • Skipped \(rep.skippedDirs) protected/build dir(s)")
                .font(.caption2)
                .foregroundStyle(.secondary)

            ForEach(repoRoots, id: \.self) { root in
                let configs = grouped[root] ?? []
                let repoAudit = model.scannedRepoAudits[root]
                scannedRepoCard(repoRoot: root, configs: configs, repoAudit: repoAudit)
            }
        } else {
            Text("Click Choose Folder… to scan a workspace (such as ~/dev) read-only.")
                .font(.caption)
                .foregroundStyle(.secondary)
                .padding(.vertical, 6)
        }
    }

    private func scannedRepoCard(repoRoot: String, configs: [DiscoveredConfig], repoAudit: RepoAudit?) -> some View {
        let repoName = URL(fileURLWithPath: repoRoot).lastPathComponent
        let hasInlineSecrets = configs.contains(where: \.containsSecrets)
        let hasSecretRefs = configs.contains(where: { $0.hasSecretRefs == true })
        let state = repoAudit?.migrationState ?? "unmanaged_direct"
        let isConfirming = model.confirmingAdoptRepoRoot == repoRoot
        let trackedClaudeConfig = configs.contains {
            $0.gitTracked == true && URL(fileURLWithPath: $0.configPath).lastPathComponent == ".mcp.json"
        }

        return VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 5) {
                Text(repoName)
                    .font(.callout.weight(.semibold))
                Text(stateBadgeLabel(state))
                    .font(.system(size: 9, weight: .semibold))
                    .foregroundStyle(.white)
                    .padding(.horizontal, 5)
                    .padding(.vertical, 1)
                    .background(stateBadgeColor(state), in: Capsule())
                if let owner = repoAudit?.worktreeOf {
                    Text("worktree of \(owner)")
                        .font(.system(size: 9, weight: .medium))
                        .padding(.horizontal, 5)
                        .padding(.vertical, 1)
                        .background(Color.gray.opacity(0.22), in: Capsule())
                }
                if hasSecretRefs {
                    Text("secret ref")
                        .font(.system(size: 9, weight: .medium))
                        .padding(.horizontal, 5)
                        .padding(.vertical, 1)
                        .background(Color.blue.opacity(0.18), in: Capsule())
                }
                if hasInlineSecrets {
                    Text("INLINE SECRET")
                        .font(.system(size: 9, weight: .bold))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 5)
                        .padding(.vertical, 1)
                        .background(Color.orange, in: Capsule())
                }
                Spacer()
            }

            if let explanation = repoAudit?.explanation {
                Text(explanation)
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }

            ForEach(configs) { cfg in
                VStack(alignment: .leading, spacing: 2) {
                    Text("\(cfg.format) • \(URL(fileURLWithPath: cfg.configPath).lastPathComponent) • sha \(String(cfg.sha256.prefix(10)))")
                        .font(.caption2.weight(.medium))
                        .foregroundStyle(.secondary)
                    if let perr = cfg.parseError, !perr.isEmpty {
                        Text("Parse error: \(perr)")
                            .font(.caption2)
                            .foregroundStyle(.red)
                    }
                    ForEach(cfg.servers) { srv in
                        HStack(spacing: 4) {
                            Text("• \(srv.name) (\(srv.transport), \(srv.suggestedAuthTier))")
                                .font(.caption2)
                            if srv.hasSecretRefs == true && !srv.hasInlineSecrets {
                                Text("uses secret ref")
                                    .font(.caption2)
                                    .foregroundStyle(.blue)
                            }
                            if srv.hasInlineSecrets {
                                Text("kept direct: inline secret")
                                    .font(.caption2)
                                    .foregroundStyle(.orange)
                            }
                        }
                    }
                }
            }

            if let conflicts = repoAudit?.conflicts, !conflicts.isEmpty {
                ForEach(conflicts.prefix(3)) { c in
                    Text("! \(c.message)")
                        .font(.caption2)
                        .foregroundStyle(c.severity == "critical" ? .red : .orange)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }

            if isConfirming {
                VStack(alignment: .leading, spacing: 6) {
                    Text("Writes tiny git-excluded config files for Claude, Codex, AGY & OpenCode. The source of truth stays in \(storePath).")
                        .font(.caption2)
                        .foregroundStyle(.primary)
                        .fixedSize(horizontal: false, vertical: true)
                    if state == "foreign_managed" {
                        Text("Note: B3 manages this repo. B3 may regenerate stubs unless you also opt this repo out of B3.")
                            .font(.caption2)
                            .foregroundStyle(.orange)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    Toggle("Also back up & prune conflicting global direct entries", isOn: $model.pruneGlobalOnAdopt)
                        .font(.caption2)
                        .toggleStyle(.checkbox)
                    if trackedClaudeConfig {
                        Toggle("Use ~/.claude.json for this repo to preserve tracked .mcp.json", isOn: $model.claudeLocalFallback)
                            .font(.caption2)
                            .toggleStyle(.checkbox)
                    }
                    HStack {
                        Button("Cancel") {
                            model.confirmingAdoptRepoRoot = nil
                        }
                        .buttonStyle(.bordered)
                        .controlSize(.mini)
                        Spacer()
                        Button("Confirm Adopt (with Backup)") {
                            model.adoptRepo(
                                repoRoot: repoRoot,
                                planSHA: repoAudit?.planSHA256,
                                claudeLocalFallback: trackedClaudeConfig && model.claudeLocalFallback,
                                takeoverForeign: true,
                                pruneGlobal: model.pruneGlobalOnAdopt,
                                shadowOnly: false
                            )
                        }
                        .buttonStyle(.borderedProminent)
                        .controlSize(.mini)
                    }
                }
                .padding(8)
                .background(Color.accentColor.opacity(0.08), in: RoundedRectangle(cornerRadius: 7))
            } else {
                HStack(spacing: 6) {
                    Spacer()
                    Button("Track Only") {
                        model.adoptRepo(
                            repoRoot: repoRoot,
                            planSHA: repoAudit?.planSHA256,
                            takeoverForeign: false,
                            pruneGlobal: false,
                            shadowOnly: true
                        )
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.mini)

                    if state == "clean" {
                        Button("Add to MCPScope") {
                            model.adoptRepo(
                                repoRoot: repoRoot,
                                planSHA: repoAudit?.planSHA256,
                                takeoverForeign: false,
                                pruneGlobal: false,
                                shadowOnly: false
                            )
                        }
                        .buttonStyle(.borderedProminent)
                        .controlSize(.mini)
                    } else if state != "tracked_only" || trackedClaudeConfig {
                        Button("Adopt with Backup…") {
                            model.pruneGlobalOnAdopt = false
                            model.claudeLocalFallback = (state == "tracked_only" && trackedClaudeConfig)
                            model.confirmingAdoptRepoRoot = repoRoot
                        }
                        .buttonStyle(.borderedProminent)
                        .controlSize(.mini)
                    }
                }
            }
        }
        .padding(9)
        .background(.quaternary.opacity(0.35), in: RoundedRectangle(cornerRadius: 9))
    }

    private func stateBadgeLabel(_ s: String) -> String {
        switch s {
        case "foreign_managed": return "B3 Managed"
        case "tracked_only": return "Git Tracked"
        case "unmanaged_direct": return "Direct"
        case "shadowed": return "Shadowed"
        case "proxied": return "Proxied"
        default: return "Clean"
        }
    }

    private func stateBadgeColor(_ s: String) -> Color {
        switch s {
        case "foreign_managed": return .orange
        case "tracked_only": return .purple
        case "unmanaged_direct": return .blue
        case "shadowed": return .red
        case "proxied": return .green
        default: return .teal
        }
    }

    @ViewBuilder
    private var doctorSection: some View {
        HStack {
            Text("Manifest, daemon OAuth, drift & Codex worktree trust checks.")
                .font(.caption)
                .foregroundStyle(.secondary)
            Spacer()
            Button("Re-Render All") {
                model.renderAll()
            }
            .buttonStyle(.bordered)
            .controlSize(.small)
            .disabled(model.busy)
        }

        if let doc = model.doctorReport {
            ForEach(doc.checks) { check in
                HStack(alignment: .top, spacing: 6) {
                    Image(systemName: iconForStatus(check.status))
                        .foregroundStyle(colorForStatus(check.status))
                        .font(.caption)
                    VStack(alignment: .leading, spacing: 1) {
                        Text(check.name)
                            .font(.caption.weight(.semibold))
                        Text(check.detail)
                            .font(.caption2)
                            .foregroundStyle(.secondary)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    Spacer(minLength: 0)
                }
                .padding(7)
                .background(.quaternary.opacity(0.3), in: RoundedRectangle(cornerRadius: 7))
            }
        } else {
            Button("Run Doctor Checks") {
                model.runDoctor()
            }
            .buttonStyle(.bordered)
            .controlSize(.small)
        }
    }

    private func iconForStatus(_ s: String) -> String {
        switch s {
        case "ok": return "checkmark.circle.fill"
        case "warn": return "exclamationmark.triangle.fill"
        default: return "xmark.octagon.fill"
        }
    }

    private func colorForStatus(_ s: String) -> Color {
        switch s {
        case "ok": return .green
        case "warn": return .orange
        default: return .red
        }
    }

    private func formatBytes(_ n: Int64) -> String {
        if n < 1024 { return "\(n)B" }
        if n < 1024 * 1024 { return String(format: "%.1fKB", Double(n) / 1024.0) }
        return String(format: "%.1fMB", Double(n) / (1024.0 * 1024.0))
    }

    private var footerBar: some View {
        HStack {
            if let path = model.snapshot?.manifestPath {
                Text(path)
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                    .truncationMode(.head)
            }
            Spacer()
            Button("Quit") {
                NSApp.terminate(nil)
            }
            .buttonStyle(.borderless)
            .font(.caption)
        }
    }
}
