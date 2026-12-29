import MCPScopeCore
import SwiftUI

/// The menu bar panel. It has a fixed width, and it is as tall as its content. Each opening needs a new identity:
/// then the search is empty, every row is in its place, and the keyboard is in the right field.
public struct PanelRootView: View {
    private let store: AppStore
    private let query: String

    /// - Parameter query: What stands in the search field at the start. Pictures use it.
    public init(store: AppStore, query: String = "") {
        self.store = store
        self.query = query
    }

    // The window of the panel keeps this value for ever, and a model in it would live as long. A new identity
    // only runs the body again.
    public var body: some View {
        OpenPanel(PanelModel(store: store, query: query))
            .tint(Theme.brand)
            .environment(store)
    }
}

/// The panel from its opening until it closes.
private struct OpenPanel: View {
    @Environment(AppStore.self) private var store
    @Environment(\.panelMaxHeight) private var maxHeight
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @FocusState private var isInField: Bool
    @State private var panel: PanelModel

    init(_ panel: PanelModel) { _panel = State(initialValue: panel) }

    var body: some View {
        PanelStack(maxHeight: min(maxHeight, Theme.panelMaxHeight)) {
            VStack(alignment: .leading, spacing: 0) {
                PanelHeader()
                PanelField(hasKeyboard: $isInField)
            }
            .padding(.top, 10)
            .padding(.bottom, 10)
            .accessibilityElement(children: .contain)
            PanelBody()
            PanelFooter()
            if let undo = store.lastSwitch { PanelUndo(undo: undo) }
        }
        // A line at the top that comes, goes or changes also moves everything below it.
        .animation(reduceMotion ? nil : .easeInOut(duration: 0.2), value: panel.lines)
        .onKeyPress(phases: [.down, .repeat]) { press in
            guard let key = PanelKey(press) else { return .ignored }
            // The arrows lead from a button back to the list.
            if key == .up || key == .down { isInField = true }
            return panel.handle(key, isRepeat: press.phase == .repeat) ? .handled : .ignored
        }
        .onChange(of: panel.spokenHighlight) { _, words in
            guard let words else { return }
            var speech = AttributedString(words)
            // The next row is worth more than the end of the last one.
            speech.accessibilitySpeechAnnouncementPriority = .high
            AccessibilityNotification.Announcement(speech).post()
        }
        .onHover { panel.isPointerInside = $0 }
        .onChange(of: store.repos.isEmpty, initial: true) { panel.holdRows() }
        // The window shows the questions. It has opened by now.
        .onChange(of: store.confirmation?.id) { _, question in
            if question != nil { store.host?.closePanel() }
        }
        .environment(panel)
    }
}

private extension PanelKey {
    /// Nil for a letter, and for every shortcut.
    init?(_ press: KeyPress) {
        guard press.modifiers.isDisjoint(with: [.command, .option, .control]) else { return nil }
        switch press.key {
        case .upArrow: self = .up
        case .downArrow: self = .down
        case .leftArrow: self = .left
        case .rightArrow: self = .right
        case .space: self = .space
        case .return: self = .enter
        case .escape: self = .escape
        default: return nil
        }
    }
}
