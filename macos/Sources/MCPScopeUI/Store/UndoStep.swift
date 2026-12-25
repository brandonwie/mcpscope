import Foundation

/// What Undo takes back. Typing and the switches share this command.
public enum UndoStep: Equatable, Sendable {
    case typing, lastSwitch
}

/// The text in the field that has the keyboard.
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
    ///   - showsSwitches: False while a form, a question or the settings have the keyboard. Nobody would see there that a
    ///     switch moves.
    public func undoStep(text: TypedText?, showsSwitches: Bool = true) -> UndoStep? {
        guard showsSwitches, let lastSwitch else { return text == nil ? nil : .typing }
        // An empty field can have something to undo too, for example after Escape has cleared a search. But the user
        // sees the offer to take back the switch, and not the old search.
        guard let text, !text.isEmpty, text.date > lastSwitch.date else { return .lastSwitch }
        return .typing
    }
}
