import MCPScopeCore
import SwiftUI

/// When a change to a server reaches the agents in a repository. It is a menu where the user can choose.
struct ServerModeMenu: View {
    @Environment(AppStore.self) private var store
    let server: RepoServerRow
    let repo: RepoRow
    /// What VoiceOver reads before the mode.
    let label: String
    /// Words that say more than the name of the mode.
    var title: String?

    var body: some View {
        if let mode = store.mode(of: server, in: repo) {
            let title = title ?? mode.current.title
            Group {
                if mode.canChoose {
                    Menu {
                        ModeChoices(server: server, repo: repo, current: mode.current, label: label)
                    } label: {
                        RowMenuLabel(title: title, symbol: "chevron.up.chevron.down").font(.detail).foregroundStyle(.detail)
                    }
                    .rowMenu()
                    .accessibilityLabel(label)
                    .accessibilityValue(title)
                } else {
                    Text(title).font(.detail).foregroundStyle(.detail).accessibilityLabel("\(label): \(title)")
                }
            }
            .help(mode.explanation)
        }
    }
}

/// Use the same choices and approval path in the repository list and in the server inspector.
struct ModeChoices: View {
    @Environment(AppStore.self) private var store
    let server: RepoServerRow
    let repo: RepoRow
    let current: Exposure
    let label: String

    var body: some View {
        Picker(label, selection: Binding(
            get: { current },
            set: { if $0 != current { store.setMode($0, of: server, in: repo) } }
        )) {
            ForEach([Exposure.gateway, .native], id: \.self) { Text(server.title(of: $0)) }
        }
        .pickerStyle(.inline)
        .labelsHidden()
    }
}
