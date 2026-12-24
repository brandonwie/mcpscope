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
        Form { Text("Settings") }
            .formStyle(.grouped)
            .frame(width: 540)
            .environment(store)
    }
}
