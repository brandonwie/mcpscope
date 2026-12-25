import AppKit
import MCPScopeUI

/// Knows when the user has typed last. The undo manager of a text field knows only what, and not when.
@MainActor
final class TypingWatch: NSObject {
    private weak var lastText: NSText?
    private var lastChange = Date.distantPast

    override init() {
        super.init()
        NotificationCenter.default.addObserver(self, selector: #selector(textChanged), name: NSText.didChangeNotification, object: nil)
    }

    /// The text field that has the keyboard. Nil when there is none, and when it has nothing to undo.
    var undoable: (text: TypedText, undoManager: UndoManager)? {
        guard let text = NSApp.keyWindow?.firstResponder as? NSText, let undoManager = text.undoManager, undoManager.canUndo else { return nil }
        return (TypedText(date: text === lastText ? lastChange : .distantPast, isEmpty: text.string.isEmpty), undoManager)
    }

    @objc private func textChanged(_ notification: Notification) {
        lastText = notification.object as? NSText
        lastChange = .now
    }
}
