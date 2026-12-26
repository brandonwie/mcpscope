import MCPScopeCore
import SwiftUI

/// The way into MCPScope: a repository to connect, and the servers that the agents have already.
struct ConnectView: View {
    @Environment(AppStore.self) private var store
    @State private var isDropTarget = false

    var body: some View {
        PageForm {
            if store.hasLegacyHome {
                OldData()
            } else if store.settingsObstacle != nil, let problem = store.serviceProblem {
                Section { AnswerBlock(answer: Answer(lines: [store.line(problem)])) }
            } else {
                FolderSection(isFirstStart: store.isFirstStart, isDropTarget: isDropTarget)
                ImportSection()
                if store.isFirstStart { CommandLineToolHint() }
            }
        }
        .navigationTitle(Route.Section.connect.title)
        .dropDestination(for: URL.self) { items, _ in store.canUseSettings && store.scan(dropped: items) } isTargeted: { isDropTarget = $0 }
        // Somebody can also import servers and connect repositories in the Terminal while the page is open, or repair the settings.
        .task(id: store.canUseSettings ? store.servers.map(\.name) : nil) { if store.canUseSettings { store.loadImports() } }
        .task(id: store.repos.map { [$0.slug] + $0.vendors }) { await store.checkChangedRepos() }
        // The user comes back, perhaps from Codex and with a yes there.
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.didBecomeActiveNotification)) { _ in
            Task { await store.checkChangedRepos() }
        }
    }
}

/// The service does not start while the files of version 0.2 are at their old place, so nothing else can work.
private struct OldData: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        Section {
            HStack(spacing: Theme.gap) {
                GlyphView(glyph: .critical, size: 26).frame(width: 32)
                VStack(alignment: .leading, spacing: 2) {
                    Text("Your data must move once").font(.pageHeadline).accessibilityAddTraits(.isHeader)
                    Text("Then the service can start, and you can connect repositories.").font(.callout).foregroundStyle(.detail)
                }
                Spacer(minLength: Theme.gap)
                LateProgress(isActive: store.isPending(.global(.migration)))
                Button("Move Data…") { store.askToMoveData() }
                    .buttonStyle(.borderedProminent)
                    .disabled(store.isPending(.global(.migration)))
            }
            .padding(.vertical, 6)
        }
    }
}

/// One quiet line for new users. The settings have the same button.
private struct CommandLineToolHint: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        if let link = store.cliLink, !link.installed, !link.conflict, link.otherCopy == nil {
            Section {
                FactRow("Command Line Tool", CommandLineToolNote(link).text) {
                    LateProgress(isActive: store.isPending(.global(.commandLineTool)))
                    Button("Install") { store.setCommandLineTool(installed: true) }
                        .disabled(store.isPending(.global(.commandLineTool)))
                }
            }
        }
    }
}
