import MCPScopeCore
import SwiftUI

/// The two commands that are always there, with clear icons, labels and shortcut hints.
struct PanelFooter: View {
    @Environment(AppStore.self) private var store
    @Environment(PanelModel.self) private var panel

    var body: some View {
        VStack(spacing: 2) {
            PanelDivider().padding(.bottom, 4)
            // During a search the words about Return take the place of the menu, so the footer keeps its height.
            if let hint = panel.hint {
                HStack(spacing: Theme.gap) {
                    Image(systemName: "return")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(.detail)
                        .frame(width: Theme.gutter)
                        .accessibilityHidden(true)
                    Text(hint)
                        .font(.detail)
                        .foregroundStyle(.detail)
                        .lineLimit(2)
                }
                .padding(.horizontal, Theme.panelEdge)
                .frame(maxWidth: .infinity, minHeight: Theme.panelRow, alignment: .leading)
            } else if panel.content == .reading || !store.serversToPause.isEmpty {
                PauseMenu()
            }
            OpenWindowRow(place: panel.placeToOpen)
        }
        .padding(.bottom, 6)
    }
}

private struct PauseMenu: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        Menu {
            ForEach(store.serversToPause) { server in
                Toggle(server.effectiveStdioMode == "direct" ? "\(server.name) (Live only)" : server.name, isOn: Binding(get: { server.isPaused }, set: { store.setPaused($0, server: server.name) }))
            }
        } label: {
            FooterLabel(
                symbol: "pause.circle",
                titles: [store.serversToPause.contains { $0.effectiveStdioMode == "direct" } ? "Pause a Server" : "Pause a Server Everywhere"]
            ) {
                Image(systemName: "chevron.right")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(.detail)
                    .accessibilityHidden(true)
            }
        }
        .menuStyle(.button)
        .buttonStyle(PanelRowStyle())
        .menuIndicator(.hidden)
        // Only the service can pause a server.
        .disabled(store.serviceObstacle != nil)
        .help(store.serviceObstacle ?? "")
    }
}

private struct OpenWindowRow: View {
    @Environment(AppStore.self) private var store
    /// Nil opens the window where it was.
    let place: (name: String, route: Route)?

    var body: some View {
        Button { store.leavePanel(for: place?.route ?? store.route) } label: {
            FooterLabel(
                symbol: "macwindow",
                titles: place.map { ["Open \($0.name) in MCPScope", "Open \($0.name)"] } ?? ["Open MCPScope"]
            ) {
                ShortcutHint("⌘0")
            }
        }
        .buttonStyle(PanelRowStyle())
        .keyboardShortcut("0")
    }
}

/// Offers to take back the last switch. It stands at the very end, and `PanelStack` keeps its room free, so that
/// nothing above it moves.
struct PanelUndo: View {
    /// The line, a row with two lines of text, and the same room above and below them as in the footer.
    static let height: CGFloat = 1 + 6 + Theme.panelRow + 6

    @Environment(AppStore.self) private var store
    @Environment(PanelModel.self) private var panel
    let undo: SwitchUndo

    var body: some View {
        VStack(spacing: 6) {
            PanelDivider()
            Button { store.undoLastSwitch() } label: {
                HStack(spacing: 0) {
                    Image(systemName: "arrow.uturn.backward.circle.fill")
                        .font(.system(size: 14, weight: .medium))
                        .foregroundStyle(.brandInk)
                        .frame(width: Theme.gutter)
                        .padding(.trailing, Theme.gap)
                        .accessibilityHidden(true)
                    Text(undo.text)
                        .font(.detail)
                        .foregroundStyle(.detail)
                        .lineLimit(2)
                        .fixedSize(horizontal: false, vertical: true)
                    Spacer(minLength: Theme.gap)
                    Text("Undo")
                        .font(.system(size: 13.5, weight: .semibold))
                        .foregroundStyle(.brandInk)
                        .fixedSize()
                        .padding(.trailing, Theme.gap)
                    // It leaves its room free, so that no word moves while somebody types.
                    ShortcutHint("⌘Z").opacity(panel.undoesSwitch ? 1 : 0)
                }
                .frame(height: Theme.panelRow)
            }
            .buttonStyle(PanelRowStyle())
            .keyboardShortcut(panel.undoesSwitch ? KeyboardShortcut("z") : nil)
            .accessibilityLabel("Undo: \(undo.text)")
        }
        .frame(height: Self.height, alignment: .top)
    }
}

/// The icon and title of a command with something small at its right end. Of several titles it takes the first that fits.
private struct FooterLabel<Aside: View>: View {
    let symbol: String
    let titles: [String]
    @ViewBuilder let aside: Aside

    var body: some View {
        HStack(spacing: 0) {
            Image(systemName: symbol)
                .font(.system(size: 14, weight: .medium))
                .foregroundStyle(.detail)
                .frame(width: Theme.gutter)
                .padding(.trailing, Theme.gap)
                .accessibilityHidden(true)
            ViewThatFits(in: .horizontal) {
                ForEach(titles, id: \.self) { Text($0).lineLimit(1).truncationMode(.middle) }
            }
            Spacer(minLength: Theme.gap)
            aside
        }
        .font(.panelBody)
        .frame(height: Theme.panelRow)
    }
}
