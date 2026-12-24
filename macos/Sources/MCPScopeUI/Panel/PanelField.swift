import AppKit
import SwiftUI

/// The search field. It has the keyboard as long as the panel is open, also while nobody can see it. So the
/// first letter already lands in it, and input methods work.
struct PanelField: View {
    @Environment(PanelModel.self) private var panel
    @FocusState private var hasKeyboard: Bool

    var body: some View {
        @Bindable var panel = panel
        let isVisible = panel.hasLongLists || !panel.query.isEmpty
        HStack(spacing: 6) {
            Image(systemName: "magnifyingglass").foregroundStyle(.detail).accessibilityHidden(true)
            TextField("Search", text: $panel.query, prompt: Text("Search servers and repositories"))
                .textFieldStyle(.plain)
                .font(.system(size: 13))
                .autocorrectionDisabled()
                .focused($hasKeyboard)
                .accessibilityLabel("Search servers and repositories")
                .background {
                    FieldWatcher(text: panel.query) { panel.query = $0 } keyboardIsFree: { hasKeyboard = true }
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
}

/// Tells what the text field of SwiftUI keeps to itself: the letters that an input method has not finished, and
/// that no control has the keyboard. A Korean syllable is only finished when the next one begins.
private struct FieldWatcher: NSViewRepresentable {
    let text: String
    let textChanged: (String) -> Void
    let keyboardIsFree: () -> Void

    func makeNSView(context: Context) -> Watcher { Watcher() }

    func updateNSView(_ view: Watcher, context: Context) {
        (view.textChanged, view.keyboardIsFree) = (textChanged, keyboardIsFree)
        view.text = text
    }

    final class Watcher: NSView {
        var textChanged: (String) -> Void = { _ in }
        var keyboardIsFree: () -> Void = {}
        var text = "" {
            didSet { if text.isEmpty, !oldValue.isEmpty { discardUnfinishedText() } }
        }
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
                DispatchQueue.main.async { self?.lookForFreeKeyboard() }
            }
        }

        @objc private func windowBecameKey(_ notification: Notification) {
            if notification.object as? NSWindow === window { lookForFreeKeyboard() }
        }

        /// The window itself is the first responder when no control in it has the keyboard. All windows share one
        /// text editor, so a window behind another one must not take it back.
        private func lookForFreeKeyboard() {
            guard let window, window.firstResponder === window, NSApp.windows.filter(\.isKeyWindow) == [window] else { return }
            keyboardIsFree()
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
