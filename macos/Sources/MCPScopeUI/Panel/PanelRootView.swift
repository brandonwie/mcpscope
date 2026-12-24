import MCPScopeCore
import SwiftUI

/// The menu bar panel. It has a fixed width, and it is as tall as its content.
public struct PanelRootView: View {
    private let store: AppStore

    public init(store: AppStore) { self.store = store }

    public var body: some View {
        AnswerBlock(style: .panel)
            .padding(Theme.panelEdge)
            .frame(width: Theme.panelWidth)
            .environment(store)
    }
}
