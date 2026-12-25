import MCPScopeCore
import SwiftUI

/// One server of a repository.
struct RepositoryServerRow: View {
    @Environment(AppStore.self) private var store
    let server: RepoServerRow
    let repo: RepoRow
    /// What the tests of other servers have found too. It stands above the list.
    let shared: SharedFindings
    /// The problem whose button is the prominent one of the page.
    let first: TestProblem?

    var body: some View {
        Group {
            if store.hasSwitch(server, in: repo) {
                ServerWithSwitch(server: server, repo: repo, shared: shared, first: first)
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
                        RepositoryModeMenu(server: server, repo: repo).frame(width: 118, alignment: .leading)
                        stateAndSwitch(state).frame(width: 222, alignment: .trailing)
                    }
                }
            }
            if let result, let own, !(own.problems.isEmpty && own.notes.isEmpty) {
                TestFindings(problems: own.problems, notes: own.notes, repo: repo,
                             offered: Set(shared.problems.filter(result.problems.contains).map(\.repair)), first: first)
            }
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
                .controlSize(.small)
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
            .frame(width: isNarrow ? nil : 128, alignment: .leading)
        }
        .readsAs([name, fact?.spoken].compactMap { $0 }.joined(separator: ", "), hint: hint)
    }
}

/// When a change to the server reaches the agents. A menu where the user can choose.
private struct RepositoryModeMenu: View {
    @Environment(AppStore.self) private var store
    let server: RepoServerRow
    let repo: RepoRow

    var body: some View {
        if let mode = store.mode(of: server, in: repo) {
            if mode.canChoose {
                Menu {
                    Picker("Changes to \(server.name)", selection: Binding(
                        get: { mode.current },
                        set: { if $0 != mode.current { store.setMode($0, of: server, in: repo) } }
                    )) {
                        ForEach([Exposure.gateway, .native], id: \.self) { Text(server.title(of: $0)) }
                    }
                    .pickerStyle(.inline)
                    .labelsHidden()
                } label: {
                    RowMenuLabel(title: mode.current.title, symbol: "chevron.up.chevron.down").font(.detail).foregroundStyle(.detail)
                }
                .rowMenu()
                .help(mode.explanation)
                .accessibilityLabel("Changes to \(server.name)")
                .accessibilityValue(mode.current.title)
            } else {
                Text(mode.current.title)
                    .font(.detail).foregroundStyle(.detail).help(mode.explanation)
                    .accessibilityLabel("Changes to \(server.name): \(mode.current.title)")
            }
        }
    }
}

private struct RepositoryServerMenu: View {
    @Environment(AppStore.self) private var store
    let server: RepoServerRow
    let repo: RepoRow

    var body: some View {
        Button("Show in Servers") { store.show(.servers(server.name)) }
        if store.hasSwitch(server, in: repo) {
            let reason = store.whyNotTested(server)
            Button("Test Connection") { store.testConnections(in: repo.slug, of: [server.name]) }
                .disabled(reason != nil).help(reason ?? "")
            // The words of the test itself, for somebody who looks for the cause.
            if let source = store.testResult(of: server.name, in: repo.slug)?.source, !source.isEmpty {
                Button("Copy Test Result") { Clipboard.copy(source) }
            }
            if store.canPause(server.name) {
                Button(server.isPaused ? "Resume" : "Pause Everywhere") { store.setPaused(!server.isPaused, server: server.name) }
                    .disabled(store.serviceObstacle != nil).help(store.serviceObstacle ?? "")
            }
            CopyCommandButton(store.command(for: .serverInRepo(server: server.name, repo: repo.slug)))
        }
        Divider()
        Button("Remove from \(repo.slug)") { store.takeOff(server.name, from: repo.slug) }
    }
}
