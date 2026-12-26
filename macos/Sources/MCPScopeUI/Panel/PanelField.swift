import AppKit
import SwiftUI

/// The search field. It has the keyboard as long as the panel is open, also while nobody can see it. So the
/// first letter already lands in it, and input methods work.
struct PanelField: View {
    @Environment(PanelModel.self) private var panel
    @Environment(\.colorScheme) private var colorScheme
    let hasKeyboard: FocusState<Bool>.Binding

    var body: some View {
        @Bindable var panel = panel
        let isVisible = panel.hasLongLists || !panel.query.isEmpty
        HStack(spacing: 6) {
            Image(systemName: "magnifyingglass").foregroundStyle(.detail).accessibilityHidden(true)
            TextField("Search", text: $panel.query, prompt: Text(""))
                .textFieldStyle(.plain)
                .overlay(alignment: .leading) { if panel.query.isEmpty { prompt } }
                .font(.system(size: 13))
                .autocorrectionDisabled()
                .focused(hasKeyboard)
                .accessibilityLabel("Search servers, repos or worktrees")
                .background {
                    FieldWatcher(text: panel.query) { panel.query = $0 } takesKeyboard: { hasKeyboard.wrappedValue = true }
                        keyboardMoved: { panel.isKeyboardOnButton = $0 }
                }
            if !panel.query.isEmpty {
                Button("Clear", systemImage: "xmark.circle.fill") { panel.query = "" }
                    .labelStyle(.iconOnly)
                    .buttonStyle(.borderless)
                    .help("Clear the search")
            }
        }
        .padding(.horizontal, 8)
        .frame(height: 28)
        .background(.primary.opacity(0.08), in: RoundedRectangle(cornerRadius: 7))
        .padding(.top, 10)
        .padding(.horizontal, Theme.panelEdge)
        // Without a height nobody sees it, but VoiceOver still finds it.
        .frame(height: isVisible ? nil : 0, alignment: .top)
        .clipped()
    }

    /// The field is lighter than the panel. In dark mode the system's colour for a prompt is too weak on it, and a text
    /// field takes no other colour.
    private var prompt: some View {
        Text("Search servers, repos or worktrees")
            .foregroundStyle(colorScheme == .dark ? AnyShapeStyle(.primary) : AnyShapeStyle(.detail))
            .allowsHitTesting(false)
            .accessibilityHidden(true)
    }
}

/// Tells what the text field of SwiftUI keeps to itself: the letters that an input method has not finished, when the
/// field should take the keyboard, and whether a button has it now. A Korean syllable is only finished when the next
/// one begins.
private struct FieldWatcher: NSViewRepresentable {
    let text: String
    let textChanged: (String) -> Void
    let takesKeyboard: () -> Void
    let keyboardMoved: (_ isOnButton: Bool) -> Void

    func makeNSView(context: Context) -> Watcher { Watcher() }

    func updateNSView(_ view: Watcher, context: Context) {
        (view.textChanged, view.takesKeyboard, view.keyboardMoved) = (textChanged, takesKeyboard, keyboardMoved)
        view.text = text
    }

    final class Watcher: NSView {
        var textChanged: (String) -> Void = { _ in }
        var takesKeyboard: () -> Void = {}
        var keyboardMoved: (Bool) -> Void = { _ in }
        var text = "" {
            didSet { if text.isEmpty, !oldValue.isEmpty { discardUnfinishedText() } }
        }
        /// The panel has just opened. With "Keyboard navigation" on in the System Settings, macOS gives the keyboard to
        /// the first button then, and the letters that somebody types would go nowhere.
        private var isNew = true
        private var responder: NSKeyValueObservation?

        init() {
            super.init(frame: .zero)
            let center = NotificationCenter.default
            center.addObserver(self, selector: #selector(textDidChange), name: NSControl.textDidChangeNotification, object: nil)
            center.addObserver(self, selector: #selector(windowBecameKey), name: NSWindow.didBecomeKeyNotification, object: nil)
        }

        @available(*, unavailable)
        required init?(coder: NSCoder) { fatalError("not used") }

        override func viewDidMoveToWindow() {
            super.viewDidMoveToWindow()
            responder = window?.observe(\.firstResponder, options: .initial) { [weak self] _, _ in
                // The window is in the middle of a change now, so look after it.
                DispatchQueue.main.async { self?.lookForKeyboard() }
            }
        }

        @objc private func windowBecameKey(_ notification: Notification) {
            guard let window, notification.object as? NSWindow === window else { return }
            isNew = true
            lookForKeyboard()
        }

        /// The field takes the keyboard at the opening, and later when no control has it. Then the window itself is
        /// the first responder. All windows share one text editor, so a window behind another one must not take it back.
        private func lookForKeyboard() {
            guard let window else { return }
            if isNew || window.firstResponder === window, NSApp.windows.filter(\.isKeyWindow) == [window] {
                isNew = false
                takesKeyboard()
            } else {
                keyboardMoved(window.firstResponder !== window && !(window.firstResponder is NSText))
            }
        }

        @objc private func textDidChange(_ notification: Notification) {
            guard let editor = notification.userInfo?["NSFieldEditor"] as? NSText, let window, editor.window === window else { return }
            textChanged(editor.string)
        }

        /// SwiftUI has not seen these letters, so it does not take them away when the search is cleared.
        private func discardUnfinishedText() {
            guard let editor = window?.firstResponder as? NSTextView, editor.hasMarkedText() else { return }
            editor.inputContext?.discardMarkedText()
            editor.string = ""
        }
    }
}
