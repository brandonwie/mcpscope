import SwiftUI

/// The commands of the app that are not about a server.
struct MoreMenu: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        Menu {
            Button("Open Overview") { store.leavePanel(for: .overview) }
            Button("Connect Repository…") { store.chooseFolderFromPanel() }
            Divider()
            Button("Settings…") { store.leavePanel(for: .settings) }.keyboardShortcut(",")
            if let manual = URL(string: "https://github.com/brandonwie/mcpscope#readme") {
                Button("Help") {
                    store.host?.open(manual)
                    store.host?.closePanel()
                }
            }
            Divider()
            Button("Quit MCPScope") { store.host?.quit() }
        } label: {
            Label("More", systemImage: "ellipsis.circle")
                .labelStyle(.iconOnly)
                .font(.system(size: 16))
                .foregroundStyle(.detail)
                .frame(width: 22, height: 24, alignment: .trailing)
                .contentShape(Rectangle())
        }
        .menuStyle(.button)
        .buttonStyle(.plain)
        .menuIndicator(.hidden)
        .fixedSize()
        .help("More")
    }
}
