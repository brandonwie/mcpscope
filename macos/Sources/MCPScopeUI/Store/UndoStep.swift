import Foundation

/// What Undo takes back. Typing and the switches share this command.
public enum UndoStep: Equatable, Sendable {
    case typing, lastSwitch
}

/// The text in the field that has the keyboard. The field can undo something in it.
public struct TypedText: Equatable, Sendable {
    /// When it changed last.
    let date: Date
    let isEmpty: Bool

    public init(date: Date, isEmpty: Bool) {
        self.date = date
        self.isEmpty = isEmpty
    }
}

extension AppStore {
    /// Undo takes back what came last: typing or a switch. Nil when there is nothing to take back.
    ///
    /// - Parameters:
    ///   - text: Nil when no text field has the keyboard, or when that field has nothing to undo.
    ///   - isInForm: A form or a question has the keyboard. The switches are behind it, so they must not move.
    public func undoStep(text: TypedText?, isInForm: Bool = false) -> UndoStep? {
        guard let lastSwitch, !isInForm else { return text == nil ? nil : .typing }
        // An empty field can have something to undo too, for example after Escape has cleared a search. But the user
        // sees the offer to take back the switch, and not the old search.
        guard let text, !text.isEmpty, text.date > lastSwitch.date else { return .lastSwitch }
        return .typing
    }
}
