import MCPScopeCore
import SwiftUI

/// The content of the settings window.
public struct SettingsView: View {
    private let store: AppStore

    public init(store: AppStore) { self.store = store }

    public var body: some View {
        Form { Text("Settings") }
            .formStyle(.grouped)
            .frame(width: 540)
            .environment(store)
    }
}
