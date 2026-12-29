import SwiftUI

/// The commands of the app that are not about a server.
struct MoreMenu: View {
    @Environment(AppStore.self) private var store
    @Environment(\.colorSchemeContrast) private var contrast
    @State private var isHovered = false

    var body: some View {
        Menu {
            Button {
                store.leavePanel(for: .overview)
            } label: {
                Label("Open Overview", systemImage: "gauge.with.dots.needle.50percent")
            }
            Button {
                store.leavePanel(for: .global())
            } label: {
                Label("Open Global Servers", systemImage: "globe")
            }
            Button {
                store.chooseFolderFromPanel()
            } label: {
                Label("Connect Repository…", systemImage: "folder.badge.plus")
            }
            Divider()
            Button {
                store.leavePanel(for: .settings)
            } label: {
                Label("Settings…", systemImage: "gearshape")
            }
            .keyboardShortcut(",")
            if let manual = URL(string: "https://github.com/brandonwie/mcpscope#readme") {
                Button {
                    store.host?.open(manual)
                    store.host?.closePanel()
                } label: {
                    Label("Help", systemImage: "questionmark.circle")
                }
            }
            Divider()
            Button {
                store.host?.quit()
            } label: {
                Label("Quit MCPScope", systemImage: "power")
            }
        } label: {
            Label("More", systemImage: "ellipsis")
                .labelStyle(.iconOnly)
                .font(.system(size: 14, weight: .semibold))
                .foregroundStyle(isHovered ? AnyShapeStyle(.primary) : AnyShapeStyle(.detail))
                .frame(width: 28, height: 28)
                .background {
                    RoundedRectangle(cornerRadius: 7, style: .continuous)
                        .fill(isHovered ? AnyShapeStyle(.cardHoverFill) : AnyShapeStyle(Color.primary.opacity(0.05)))
                        .strokeBorder(
                            isHovered || contrast == .increased ? AnyShapeStyle(.cardBorder) : AnyShapeStyle(Color.clear),
                            lineWidth: contrast == .increased ? 1.25 : 1
                        )
                }
                .contentShape(RoundedRectangle(cornerRadius: 7, style: .continuous))
        }
        .menuStyle(.button)
        .buttonStyle(.plain)
        .menuIndicator(.hidden)
        .onHover { isHovered = $0 }
        .fixedSize()
        .help("More")
    }
}
