import AppKit

/// The text fields in the windows that the user types in, for the time that the panel is open.
///
/// SwiftUI has only one editor for the text fields of all windows. The search of the panel takes it away from a field
/// in a window, and nobody gives it back when the panel closes.
@MainActor
struct EditedFields {
    private let fields: [(field: NSTextField, selection: NSRange)]

    init() {
        fields = NSApp.windows.compactMap { window in
            guard let editor = window.firstResponder as? NSTextView, editor.isFieldEditor, let field = editor.delegate as? NSTextField else { return nil }
            return (field, editor.selectedRange())
        }
    }

    /// Lets the user go on in the fields that have lost the editor.
    func resume() {
        for (field, selection) in fields {
            guard let window = field.window, window.firstResponder === window else { continue }
            window.makeFirstResponder(field)
            field.currentEditor()?.selectedRange = selection
        }
    }
}
