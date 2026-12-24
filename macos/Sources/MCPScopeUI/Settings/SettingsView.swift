import AppKit
import MCPScopeCore
import SwiftUI

/// The content of the settings window.
public struct SettingsView: View {
    private let store: AppStore
    private let loginItem: (any LoginItemManaging)?

    /// - Parameter loginItem: Without one, the app cannot open at login and the settings do not offer it.
    public init(store: AppStore, loginItem: (any LoginItemManaging)? = nil) {
        self.store = store
        self.loginItem = loginItem
    }

    public var body: some View {
        ContentHeight(limit: (NSScreen.screens.map(\.visibleFrame.height).min() ?? 800) - 40) {
            Form {
                GeneralSettings(loginItem: loginItem)
                CommandLineToolSettings()
                CacheSettings()
                StorageSettings()
            }
            .formStyle(.grouped)
        }
        .environment(store)
        // The user may have changed something in the Finder, in System Settings or in the Terminal.
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.didBecomeActiveNotification)) { _ in store.refresh() }
    }
}

/// The user cannot change the size of the window, so it is as high as its content. The content scrolls only when the
/// smallest screen has no room for all of it and for a title bar.
private struct ContentHeight: Layout {
    let limit: CGFloat

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let content = subviews[0].sizeThatFits(ProposedViewSize(width: 540, height: nil))
        return CGSize(width: 540, height: min(content.height, limit))
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        subviews[0].place(at: bounds.origin, proposal: ProposedViewSize(bounds.size))
    }
}

/// Why a change in this section failed. The main window says it too, but the user looks at this window.
struct SettingsProblem: View {
    @Environment(AppStore.self) private var store
    let item: PendingItem

    var body: some View {
        if let notice = store.notices.last(where: { $0.item == item && $0.kind == .error }) {
            FactRow(notice.text, notice.detail, glyph: .problem) {
                Button("Close", systemImage: "xmark") { store.dismiss(notice) }
                    .labelStyle(.iconOnly).buttonStyle(.borderless).help("Close")
            }
        }
    }
}
