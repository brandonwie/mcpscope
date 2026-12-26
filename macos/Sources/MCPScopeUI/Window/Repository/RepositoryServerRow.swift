import MCPScopeCore
import SwiftUI

/// One server of a repository.
struct RepositoryServerRow: View {
    @Environment(AppStore.self) private var store
    let server: RepoServerRow
    let repo: RepoRow
    /// What the tests of other servers have found too. It stands above the list.
    let shared: SharedFindings
    /// What the first lines of the page repair.
    let offered: Set<TestProblem.Repair>
    /// The problem whose button is the prominent one of the page.
    let first: TestProblem?

    var body: some View {
        Group {
            if store.hasSwitch(server, in: repo) {
                ServerWithSwitch(server: server, repo: repo, shared: shared, offered: offered, first: first)
            } else {
                let word = store.state(of: server, in: repo)?.word ?? ""
                HStack(spacing: 12) {
                    ServerName(name: server.name)
                    Spacer(minLength: 0)
                    Text(word).font(.detail).foregroundStyle(.detail)
                }
                .frame(minHeight: 20)
                .readsAs("\(server.name), \(word)")
            }
        }
        // A form gives each row as much room as a page of settings with three switches needs.
        .padding(.vertical, -2)
        .contentShape(Rectangle())
        .contextMenu { RepositoryServerMenu(server: server, repo: repo) }
    }
}

/// What the server offers, when a change to it arrives, its state and its switch. Below that, what its test has found.
private struct ServerWithSwitch: View {
    @Environment(AppStore.self) private var store
    let server: RepoServerRow
    let repo: RepoRow
    let shared: SharedFindings
    let offered: Set<TestProblem.Repair>
    let first: TestProblem?

    var body: some View {
        let state = store.state(of: server, in: repo), fact = store.fact(about: server, in: repo)
        let result = store.testResult(of: server.name, in: repo.slug), own = result?.without(shared)
        // A word with a symbol, such as "Signed out", says already why there is no test.
        let reason = state?.glyph == nil ? fact?.reason : nil
        VStack(alignment: .leading, spacing: 6) {
            ViewThatFits(in: .horizontal) {
                ForEach([false, true], id: \.self) { isNarrow in
                    HStack(spacing: 12) {
                        NameAndFact(name: server.name, fact: fact, hint: reason == nil ? fact?.reason : nil,
                                    isRunning: result?.isRunning == true, isNarrow: isNarrow)
                        ServerOptions(server: server, repo: repo)
                        stateAndSwitch(state)
                    }
                }
            }
            if let result, let own, !(own.problems.isEmpty && own.notes.isEmpty) {
                let above = offered.union(store.repairsInAnswer(for: repo, server: server.name))
                TestFindings(problems: own.problems, notes: own.notes, repo: repo,
                             offered: above.union(shared.problems.filter(result.problems.contains).map(\.repair)), first: first)
            }
            if let kept = store.stillStartedNote(of: server.name, in: repo.slug) { Text(kept).detailText() }
            if let reason { Text(reason).detailText() }
        }
    }

    private func stateAndSwitch(_ state: ServerState?) -> some View {
        HStack(spacing: 4) {
            HStack(spacing: 5) {
                if let glyph = state?.glyph { GlyphView(glyph: glyph, size: 12) }
                // In a window behind another one all switches are grey, so a word also says that this one is off.
                if let word = state?.word ?? (server.enabled ? (server.isGateway ? "Live" : nil) : "Off") {
                    Text(word).font(.detail).foregroundStyle(.detail).lineLimit(1)
                }
            }
            .frame(minWidth: 30, alignment: .trailing)
            .accessibilityHidden(true) // The switch says it too.
            ServerSwitch(server: server, repo: repo, label: [server.name, repo.slug, state?.word, server.isGateway ? "Live" : nil]
                .compactMap { $0 }.joined(separator: ", "))
                .controlSize(.small)
                .help(server.isGateway ? "Live changes apply to running sessions." : repo.whenAgentsNotice)
        }
    }
}

private struct ServerName: View {
    let name: String

    var body: some View { Text(name).lineLimit(1).truncationMode(.middle).help(name) }
}

/// The name, and what is known about the server: in a column of its own, or below the name in a small window.
private struct NameAndFact: View {
    let name: String
    let fact: ServerFact?
    /// An explanation that the row does not show.
    let hint: String?
    /// The next test runs. Until it ends, the row shows the last result.
    let isRunning: Bool
    let isNarrow: Bool

    var body: some View {
        let layout = isNarrow ? AnyLayout(VStackLayout(alignment: .leading, spacing: 2)) : AnyLayout(HStackLayout(spacing: 12))
        layout {
            ServerName(name: name).frame(idealWidth: 165, maxWidth: .infinity, alignment: .leading)
            HStack(spacing: 5) {
                if let fact {
                    if let glyph = fact.glyph { GlyphView(glyph: glyph, size: 12).frame(width: 14) }
                    Text(fact.text).help(hint ?? "")
                    if isRunning, fact.glyph != .working { LateProgress(isActive: true) }
                }
            }
            .font(.detail).foregroundStyle(.detail).lineLimit(1)
            .frame(width: isNarrow ? nil : 108, alignment: .leading)
        }
        .readsAs([name, fact?.spoken].compactMap { $0 }.joined(separator: ", "), hint: hint)
    }
}

private struct ServerOptions: View {
    @Environment(AppStore.self) private var store
    let server: RepoServerRow
    let repo: RepoRow

    var body: some View {
        let catalog = store.server(server.name)
        let hasDefault = catalog.map(repo.canInherit) == true
        let scope = server.inherited == false ? "This repo"
            : server.inherited == nil && catalog?.defaultEnabled == true ? "Not applied" : "Mac default"
        Menu {
            RepositoryServerMenu(server: server, repo: repo)
        } label: {
            if hasDefault {
                RowMenuLabel(title: scope, symbol: "chevron.down").font(.detail).foregroundStyle(.secondary)
            } else {
                Image(systemName: "ellipsis.circle").frame(width: 22, height: 22)
            }
        }
        .rowMenu()
        .frame(width: 98, alignment: .leading)
        .accessibilityLabel("Options for \(server.name)")
        .accessibilityValue(hasDefault ? scope : "")
        .help("Change the scope or session settings for \(server.name)")
    }
}

/// Reuse the same choices in the panel and the window. A user can pin the
/// current value without first having to switch a working server off.
struct ScopeChoices: View {
    @Environment(AppStore.self) private var store
    let server: RepoServerRow
    let repo: RepoRow

    var body: some View {
        if let catalog = store.server(server.name), repo.canInherit(catalog) {
            let follows = server.inherited ?? (catalog.defaultEnabled == false)
            Section("Scope") {
                Button {
                    store.inheritServer(server.name, in: repo.slug)
                } label: {
                    let title = catalog.defaultEnabled == true ? "Use Mac Default (On)" : "Use Mac Default (Off)"
                    if follows { Label(title, systemImage: "checkmark") } else { Text(title) }
                }
                .disabled(follows)
                Button {
                    store.setServer(server.name, in: repo.slug, on: server.enabled)
                } label: {
                    if server.inherited == false { Label("This Repository", systemImage: "checkmark") }
                    else { Text(server.enabled ? "Keep On in This Repository" : "Keep Off in This Repository") }
                }
                .disabled(server.inherited == false)
                Button("Edit Mac Defaults…") { store.leavePanel(for: .overview) }
            }
        }
    }
}

private struct RepositoryServerMenu: View {
    @Environment(AppStore.self) private var store
    let server: RepoServerRow
    let repo: RepoRow

    var body: some View {
        ScopeChoices(server: server, repo: repo)
        if let mode = store.mode(of: server, in: repo), mode.canChoose || server.isGateway {
            Section("When to apply") {
                ModeChoices(server: server, repo: repo, current: mode.current, label: "Changes to \(server.name)")
            }
        }
        Button("Show in Servers") { store.show(.servers(server.name)) }
        if store.hasSwitch(server, in: repo) {
            let reason = store.whyNotTested(server)
            Button("Test Connection") { store.testConnections(in: repo.slug, of: [server.name]) }
                .disabled(reason != nil).help(reason ?? "")
            // The words of the test itself, for somebody who looks for the cause.
            if let source = store.testResult(of: server.name, in: repo.slug)?.source, !source.isEmpty {
                Button("Copy Test Result") { Clipboard.copy(source) }
            }
            if !server.runsDirectly, store.canPause(server.name), let catalog = store.server(server.name) {
                Button(catalog.pauseButton) { store.setPaused(!server.isPaused, server: server.name) }
                    .disabled(store.serviceObstacle != nil).help(store.serviceObstacle ?? "")
            }
            CopyCommandButton(store.command(for: .serverInRepo(server: server.name, repo: repo.slug)))
        }
        if store.server(server.name)?.defaultEnabled != true, repo.servers.contains(where: { $0.name == server.name }) {
            Divider()
            Button("Remove Entry from \(repo.slug)") { store.takeOff(server.name, from: repo.slug) }
        }
    }
}
