import SwiftUI

/// What a new user does first. Both steps are on the Connect page.
struct OverviewFirstSteps: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        VStack(alignment: .leading, spacing: 18) {
            Step(symbol: "folder.badge.plus", title: "Connect a repository",
                 text: "Choose its servers and the agents that get them. MCPScope makes a backup before it changes a file.") {
                // The answer above has the one prominent button when something is wrong.
                if store.overviewAnswer.headline.button == nil {
                    connect.buttonStyle(.borderedProminent)
                } else {
                    connect
                }
            }
            Step(symbol: "square.and.arrow.down", title: "Import the servers that your agents have", text: importText) {
                Button("Import Servers…") { store.show(.connect) }
            }
        }
        .padding(Theme.pageEdge)
    }

    private var connect: some View {
        Button("Connect Repository…") { store.show(.connect) }
    }

    /// The store looks into the settings of the agents on the first start.
    private var importText: String {
        let found = store.imports.value?.plan.candidates.filter { !$0.alreadyInCatalog } ?? []
        let agents = Set(found.flatMap(\.agents)).sorted().formatted(.list(type: .and))
        switch found.count {
        case 0: return "MCPScope reads the settings of Claude Code, Codex, Cursor and others."
        case 1: return "MCPScope found one server in the settings of \(agents)."
        default: return "MCPScope found \(found.count) servers in the settings of \(agents)."
        }
    }
}

private struct Step<Action: View>: View {
    let symbol: String
    let title: String
    let text: String
    @ViewBuilder let action: Action

    var body: some View {
        HStack(spacing: Theme.gap) {
            Image(systemName: symbol)
                .font(.system(size: 18))
                .foregroundStyle(.detail)
                .frame(width: 32)
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 2) {
                Text(title)
                Text(text).font(.detail).foregroundStyle(.detail).fixedSize(horizontal: false, vertical: true)
            }
            .accessibilityElement(children: .combine)
            Spacer(minLength: 16)
            action
        }
    }
}
