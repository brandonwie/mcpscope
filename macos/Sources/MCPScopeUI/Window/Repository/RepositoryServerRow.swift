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
            if let globalBy = store.globalOwner(of: server, in: repo) {
                GlobalCoveredServerRow(server: server, repo: repo, globalBy: globalBy, shared: shared, offered: offered, first: first)
            } else if store.hasSwitch(server, in: repo) {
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
        .frame(minHeight: 36)
        .padding(.vertical, 3)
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
                        ServerModeMenu(server: server, repo: repo, label: "Changes to \(server.name)").frame(width: 118, alignment: .leading)
                        stateAndSwitch(state).frame(width: 222, alignment: .trailing)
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
                if let word = state?.word ?? (server.enabled ? nil : "Off") {
                    Text(word).font(.detail).foregroundStyle(.detail).lineLimit(1)
                }
            }
            .accessibilityHidden(true) // The switch says it too.
            ServerSwitch(server: server, repo: repo, label: [server.name, state?.word].compactMap { $0 }.joined(separator: ", "))
        }
    }
}

/// A repository server covered by Global: clearly indicates Global and links to Global instead of toggling locally.
private struct GlobalCoveredServerRow: View {
    @Environment(AppStore.self) private var store
    let server: RepoServerRow
    let repo: RepoRow
    let globalBy: String
    let shared: SharedFindings
    let offered: Set<TestProblem.Repair>
    let first: TestProblem?

    var body: some View {
        let state = store.state(of: server, in: repo), fact = store.fact(about: server, in: repo)
        let result = store.testResult(of: server.name, in: repo.slug), own = result?.without(shared)
        VStack(alignment: .leading, spacing: 6) {
            ViewThatFits(in: .horizontal) {
                ForEach([false, true], id: \.self) { isNarrow in
                    HStack(spacing: 12) {
                        NameAndFact(name: server.name, fact: fact, hint: fact?.reason,
                                    isRunning: result?.isRunning == true, isNarrow: isNarrow)
                        HStack(spacing: 8) {
                            if let state {
                                HStack(spacing: 5) {
                                    if let glyph = state.glyph { GlyphView(glyph: glyph, size: 12) }
                                    Text(state.word).font(.detail).foregroundStyle(.detail).lineLimit(1)
                                }
                            }
                            Text(server.savedProjectLabel)
                                .font(.detail).foregroundStyle(.detail).fixedSize()
                                .help("The saved switch for \(repo.slug) returns when you turn Global off.")
                            GlobalLinkBadge(owner: globalBy, serverName: server.name) {
                                store.show(.global(globalBy))
                            }
                        }
                        .frame(minWidth: 140, alignment: .trailing)
                    }
                }
            }
            if let summary = server.partialScope(in: repo) {
                Text(summary).font(.body).foregroundStyle(.detail).fixedSize(horizontal: false, vertical: true)
            }
            if let result, let own, !(own.problems.isEmpty && own.notes.isEmpty) {
                let above = offered.union(store.repairsInAnswer(for: repo, server: server.name))
                TestFindings(problems: own.problems, notes: own.notes, repo: repo,
                             offered: above.union(shared.problems.filter(result.problems.contains).map(\.repair)), first: first)
            }
        }
    }
}

private struct ServerName: View {
    let name: String

    var body: some View { Text(name).font(.cardTitle).lineLimit(1).truncationMode(.middle).help(name) }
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
            .frame(width: isNarrow ? nil : 128, alignment: .leading)
        }
        .readsAs([name, fact?.spoken].compactMap { $0 }.joined(separator: ", "), hint: hint)
    }
}

private struct RepositoryServerMenu: View {
    @Environment(AppStore.self) private var store
    let server: RepoServerRow
    let repo: RepoRow

    var body: some View {
        let globalBy = store.globalOwner(of: server, in: repo)
        if let globalBy {
            Button("Manage in Global") { store.show(.global(globalBy)) }
        }
        Button("Show in Servers") { store.show(.servers(server.name)) }
        if globalBy != nil || store.hasSwitch(server, in: repo) {
            if globalBy == nil {
                let reason = store.whyNotTested(server)
                Button("Test Connection") { store.testConnections(in: repo.slug, of: [server.name]) }
                    .disabled(reason != nil).help(reason ?? "")
            }
            // The words of the test itself, for somebody who looks for the cause.
            if let source = store.testResult(of: server.name, in: repo.slug)?.source, !source.isEmpty {
                Button("Copy Test Result") { Clipboard.copy(source) }
            }
            if !server.runsDirectly, store.canPause(server.name), let catalog = store.server(server.name) {
                Button(catalog.pauseButton) { store.setPaused(!server.isPaused, server: server.name) }
                    .disabled(store.serviceObstacle != nil).help(store.serviceObstacle ?? "")
            }
            if globalBy == nil {
                CopyCommandButton(store.command(for: .serverInRepo(server: server.name, repo: repo.slug)))
            }
        }
        if globalBy == nil {
            Divider()
            Button("Remove from \(repo.slug)") { store.takeOff(server.name, from: repo.slug) }
        }
    }
}
