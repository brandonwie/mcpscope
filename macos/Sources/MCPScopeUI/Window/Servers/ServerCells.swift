import MCPScopeCore
import SwiftUI

/// What one column says about a server.
///
/// It gets the store from the table and not from the environment. When a search takes a row away, SwiftUI draws its
/// cells once more without the environment, and a missing store there ends the app.
struct ServerCell: View {
    let store: AppStore
    let row: ServerRow
    let kind: ServerColumns.Kind

    var body: some View {
        switch kind {
        case .server:
            Text(row.name)
                .lineLimit(1)
                .truncationMode(.middle)
                .help(row.target.isEmpty ? row.name : "\(row.name)\n\(row.target)")
        case .state:
            if let state = row.state { StateLabel(state: state, short: row.shortState) }
        case .type:
            Text(row.type).help(row.target)
        case .tools:
            ToolCount(row: row)
        case .usedBy:
            Text(store.users(of: row)).lineLimit(1).truncationMode(.tail).help(row.isGlobal ? "Available in every folder" : row.usedBy.joined(separator: "\n"))
        case let .repo(slug):
            if let repo = store.repo(slug) { RepoCheckbox(store: store, server: row.name, repo: repo) }
        }
    }
}

/// A word with its symbol.
struct StateLabel: View {
    let state: ServerState
    /// For a place without room for the word of the state.
    var short: String?

    var body: some View {
        HStack(spacing: 5) {
            // VoiceOver reads the word, and that is enough.
            if let glyph = state.glyph { GlyphView(glyph: glyph, size: 12).frame(width: 14).accessibilityHidden(true) }
            ViewThatFits(in: .horizontal) {
                Text(state.word).lineLimit(1)
                Text(short ?? state.word).lineLimit(1)
            }
            .accessibilityElement()
            .accessibilityAddTraits(.isStaticText)
            .accessibilityLabel(state.word)
        }
        .help(state.word)
    }
}

private struct ToolCount: View {
    let row: ServerRow

    var body: some View {
        if let count = row.toolCount {
            Text(count, format: .number).monospacedDigit()
        } else {
            Text(verbatim: "–")
                .foregroundStyle(.detail)
                .help("MCPScope does not know the tools of this server")
                .accessibilityLabel("Not known")
        }
    }
}

/// The switch of one server in one repository. MCPScope has none in a repository that it only reads or whose folder is
/// missing, and none for a server with own sign-in.
private struct RepoCheckbox: View {
    let store: AppStore
    let server: String
    let repo: RepoRow

    var body: some View {
        if let row = store.server(server).map(repo.row(for:)) {
            if let globalBy = store.globalOwner(of: row, in: repo) {
                Button {
                    store.show(.global(globalBy))
                } label: {
                    Image(systemName: "globe")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(.brandInk)
                        .frame(width: 32, height: 32)
                        .background {
                            RoundedRectangle(cornerRadius: 6, style: .continuous)
                                .fill(.brandWash)
                        }
                        .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
                }
                .buttonStyle(.plain)
                .help(globalBy == server
                      ? "\(server) is on globally. Click to open Global."
                      : "\(server) is covered globally by \(globalBy). Click to open Global.")
                .accessibilityLabel("\(server) in \(repo.slug), on globally")
                .accessibilityHint("Opens \(globalBy) in Global")
            } else if store.hasSwitch(row, in: repo) {
                Toggle("\(server) in \(repo.slug)", isOn: Binding(
                    get: { row.enabled },
                    set: { store.setServer(server, in: repo.slug, on: $0) }
                ))
                .toggleStyle(.checkbox)
                .controlSize(.large)
                .labelsHidden()
                .frame(minWidth: 32, minHeight: 32)
                .contentShape(Rectangle())
                .overlay(alignment: .trailing) {
                    LateProgress(isActive: store.isPending(.serverInRepo(server: server, repo: repo.slug))).offset(x: 20)
                }
            } else if !repo.hasSwitches, row.enabled {
                Image(systemName: "checkmark")
                    .foregroundStyle(.detail)
                    .help(repo.isReadOnly ? "\(repo.slug) is read only. Its agents use their own settings." : "The folder of \(repo.slug) is missing.")
                    .accessibilityLabel(repo.isReadOnly ? "On, read only" : "On, but the folder is missing")
            }
        }
    }
}
