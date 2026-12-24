import MCPScopeCore
import SwiftUI

/// The two commands that are always there, and what the last switch has done.
struct PanelFooter: View {
    @Environment(AppStore.self) private var store
    @Environment(PanelModel.self) private var panel

    var body: some View {
        VStack(spacing: 0) {
            PanelDivider().padding(.bottom, 6)
            // During a search the words about Return take the place of the menu, so the footer keeps its height.
            if let hint = panel.hint {
                Text(hint)
                    .font(.detail)
                    .foregroundStyle(.detail)
                    .lineLimit(2)
                    .padding(.leading, Theme.panelText)
                    .padding(.trailing, Theme.panelEdge)
                    .frame(maxWidth: .infinity, minHeight: Theme.panelRow, alignment: .leading)
            } else if panel.content == .reading || !store.serversToPause.isEmpty {
                PauseMenu()
            }
            OpenWindowRow(repo: panel.repoToOpen?.slug)
            if let undo = store.lastSwitch { UndoRow(undo: undo) }
        }
        .padding(.bottom, 6)
    }
}

private struct PauseMenu: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        Menu {
            ForEach(store.serversToPause) { server in
                Toggle(server.name, isOn: Binding(get: { server.isPaused }, set: { store.setPaused($0, server: server.name) }))
            }
        } label: {
            FooterLabel(titles: ["Pause a Server Everywhere"]) {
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
        .disabled(store.snapshot?.brokerReachable != true)
        .help(store.snapshot?.brokerReachable == false ? "The service must run to pause a server" : "")
    }
}

private struct OpenWindowRow: View {
    @Environment(AppStore.self) private var store
    let repo: String?

    var body: some View {
        Button { store.leavePanel(for: repo.map { .repos($0) } ?? store.route) } label: {
            FooterLabel(titles: repo.map { ["Open \($0) in MCPScope", "Open \($0)"] } ?? ["Open MCPScope"]) { ShortcutHint("⌘0") }
        }
        .buttonStyle(PanelRowStyle())
        .keyboardShortcut("0")
    }
}

/// Offers to take back the last switch. It stands at the very end, so that nothing above it moves.
private struct UndoRow: View {
    @Environment(AppStore.self) private var store
    let undo: SwitchUndo

    var body: some View {
        PanelDivider().padding(.vertical, 6)
        Button { store.undoLastSwitch() } label: {
            HStack(spacing: Theme.gap) {
                Text(undo.text).font(.detail).foregroundStyle(.detail).lineLimit(2).fixedSize(horizontal: false, vertical: true)
                Spacer(minLength: 0)
                Text("Undo").font(.panelBody).fixedSize()
                ShortcutHint("⌘Z")
            }
            .padding(.leading, Theme.gutter + Theme.gap)
            .frame(minHeight: Theme.panelRow)
        }
        .buttonStyle(PanelRowStyle())
        .keyboardShortcut("z")
        .accessibilityLabel("Undo: \(undo.text)")
    }
}

/// The title of a command with something small at its right end. Of several titles it takes the first that fits.
private struct FooterLabel<Aside: View>: View {
    let titles: [String]
    @ViewBuilder let aside: Aside

    var body: some View {
        HStack(spacing: Theme.gap) {
            ViewThatFits(in: .horizontal) {
                ForEach(titles, id: \.self) { Text($0).lineLimit(1).truncationMode(.middle) }
            }
            Spacer(minLength: 0)
            aside
        }
        .font(.panelBody)
        .padding(.leading, Theme.gutter + Theme.gap)
        .frame(height: Theme.panelRow)
    }
}
