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
        Form {
            GeneralSettings(loginItem: loginItem)
            CommandLineToolSettings()
            CacheSettings()
            StorageSettings()
        }
        .formStyle(.grouped)
        .frame(width: 540)
        // The window is as high as its content. It never scrolls.
        .fixedSize(horizontal: false, vertical: true)
        .environment(store)
        // The user may have changed something in the Finder, in System Settings or in the Terminal.
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.didBecomeActiveNotification)) { _ in store.refresh() }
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
