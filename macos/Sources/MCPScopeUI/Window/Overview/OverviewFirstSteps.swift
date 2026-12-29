import SwiftUI

/// What a new user does first. Both steps are inviting, clear action cards.
struct OverviewFirstSteps: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        PageSection("Get Started", symbol: "arrow.right.circle") {
            VStack(alignment: .leading, spacing: 12) {
                if !store.servers.isEmpty {
                    StepCard(symbol: "globe", title: "Use a server in every folder",
                             text: "Choose which agents get it. You can change your mind later.") {
                        Button("Open Global") { store.show(.global()) }
                            .buttonStyle(.bordered).controlSize(.large)
                    }
                }
                StepCard(
                    symbol: "folder.badge.plus",
                    title: "Connect a repository",
                    text: "You see what changes there before anything changes, and MCPScope makes a backup first."
                ) {
                    // The answer above has the one prominent button when something is wrong.
                    if store.overviewAnswer.headline.button == nil {
                        connect.buttonStyle(.borderedProminent).controlSize(.large)
                    } else {
                        connect.buttonStyle(.bordered).controlSize(.large)
                    }
                }
                StepCard(
                    symbol: "square.and.arrow.down",
                    title: "Import the servers that your agents have",
                    text: importText
                ) {
                    Button {
                        store.show(.connect)
                    } label: {
                        Label("Import Servers…", systemImage: "square.and.arrow.down")
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.large)
                }
            }
        }
    }

    private var connect: some View {
        Button {
            store.chooseFolder()
        } label: {
            Label("Connect Repository…", systemImage: "folder.badge.plus")
        }
    }

    /// The store looks into the settings of the agents on the first start.
    private var importText: String {
        let found = store.imports.value?.plan.candidates.filter { !$0.alreadyInCatalog } ?? []
        let agents = Set(found.flatMap(\.agents)).sorted().inWords
        switch found.count {
        case 0: return "MCPScope reads the settings of Claude Code, Codex, Cursor and others."
        case 1: return "MCPScope found one server in the settings of \(agents)."
        default: return "MCPScope found \(found.count) servers in the settings of \(agents)."
        }
    }
}

private struct StepCard<Action: View>: View {
    @Environment(\.colorSchemeContrast) private var contrast
    let symbol: String
    let title: String
    let text: String
    @ViewBuilder let action: Action

    var body: some View {
        SectionCard(padding: 16) {
            ViewThatFits(in: .horizontal) {
                HStack(alignment: .center, spacing: 14) {
                    badge
                    copy
                    Spacer(minLength: 16)
                    action.fixedSize()
                }
                VStack(alignment: .leading, spacing: 12) {
                    HStack(alignment: .top, spacing: 14) {
                        badge
                        copy
                    }
                    action.padding(.leading, 54)
                }
            }
        }
    }

    private var badge: some View {
        ZStack {
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .fill(.brandWash)
                .strokeBorder(
                    contrast == .increased ? Theme.brand : Theme.brand.opacity(0.25),
                    lineWidth: contrast == .increased ? 1.5 : 1
                )
            Image(systemName: symbol)
                .font(.system(size: 18, weight: .semibold))
                .foregroundStyle(.brandInk)
        }
        .frame(width: 40, height: 40)
        .accessibilityHidden(true)
    }

    private var copy: some View {
        VStack(alignment: .leading, spacing: 3) {
            Text(title)
                .font(.cardTitle)
                .foregroundStyle(.primary)
            Text(text)
                .font(.callout)
                .foregroundStyle(.detail)
                .fixedSize(horizontal: false, vertical: true)
        }
        .frame(minWidth: 220, alignment: .leading)
        .accessibilityElement(children: .combine)
    }
}
