import MCPScopeCore
import SwiftUI

/// One server of a repository: what it offers, when a change to it arrives, its state and its switch.
struct RepositoryServerRow: View {
    @Environment(AppStore.self) private var store
    let server: RepoServerRow
    let repo: RepoRow

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            if store.hasSwitch(server, in: repo) {
                ViewThatFits(in: .horizontal) {
                    line(isNarrow: false)
                    line(isNarrow: true)
                }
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
            if let result = store.testResult(of: server.name, in: repo.slug) {
                RepositoryTestDetails(result: result, server: server.name, repo: repo)
            }
        }
        // A form gives each row as much room as a page of settings with three switches needs.
        .padding(.vertical, -2)
        .contentShape(Rectangle())
        .contextMenu { RepositoryServerMenu(server: server, repo: repo) }
    }

    private func line(isNarrow: Bool) -> some View {
        HStack(spacing: 12) {
            NameAndFact(name: server.name, fact: store.fact(about: server, in: repo),
                        isRunning: store.connectionTest(of: server.name, in: repo.slug).isLoading, isNarrow: isNarrow)
            RepositoryModeMenu(server: server, repo: repo).frame(width: 118, alignment: .leading)
            stateAndSwitch.frame(width: 222, alignment: .trailing)
        }
    }

    private var stateAndSwitch: some View {
        let state = store.state(of: server, in: repo)
        return HStack(spacing: 4) {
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
                    Text(fact.text).help(fact.reason ?? "")
                    if isRunning, fact.glyph != .working { LateProgress(isActive: true) }
                }
            }
            .font(.detail).foregroundStyle(.detail).lineLimit(1)
            .frame(width: isNarrow ? nil : 128, alignment: .leading)
        }
        .readsAs([name, fact?.glyph == .fine ? "Works" : nil, fact?.text].compactMap { $0 }.joined(separator: ", "), hint: fact?.reason)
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

/// Why the last test failed, each reason with the button that helps.
private struct RepositoryTestDetails: View {
    @Environment(AppStore.self) private var store
    let result: TestResult
    let server: String
    let repo: RepoRow

    var body: some View {
        ForEach(result.problems) { problem in
            HStack(alignment: .firstTextBaseline, spacing: 12) {
                line(problem.text)
                // One button is enough when it repairs two problems.
                if result.problems.first(where: { $0.repair == problem.repair }) == problem {
                    Button(problem.repair.title) { store.repair(problem.repair, for: server, in: repo.slug) }
                        .controlSize(.small)
                        .disabled(store.isRepairing(problem.repair, for: server, in: repo.slug))
                }
            }
        }
        ForEach(result.notes, id: \.self) { line($0) }
    }

    private func line(_ text: String) -> some View {
        Text(text)
            .font(.detail).foregroundStyle(.detail).textSelection(.enabled)
            .fixedSize(horizontal: false, vertical: true)
            .frame(maxWidth: .infinity, alignment: .leading)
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
            Button("Test Connection") { store.testConnection(of: server.name, in: repo.slug) }
                .disabled(reason != nil).help(reason ?? "")
            if store.canPause(server.name) {
                Button(server.isPaused ? "Resume" : "Pause Everywhere") { store.setPaused(!server.isPaused, server: server.name) }
            }
            CopyCommandButton(store.command(for: .serverInRepo(server: server.name, repo: repo.slug)))
        }
        Divider()
        Button("Remove from \(repo.slug)") { store.takeOff(server.name, from: repo.slug) }
    }
}
