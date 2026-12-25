import MCPScopeCore

/// One line at the top of the panel: what is wrong or paused, and the button that helps.
package struct PanelLine: Equatable, Identifiable {
    /// What the line is about. It stays the same while the words change, for example during a sign-in.
    package let id: String
    package var glyph: StateGlyph?
    package var title: String
    package var detail: String?
    /// A second sentence for the detail. It only shows when both fit into one line.
    package var addition: String?
    package var problem: AttentionItem?
    /// The title of the button that repairs the problem.
    package var button: String?

    package init(id: String, glyph: StateGlyph?, title: String, detail: String? = nil, problem: AttentionItem? = nil, button: String? = nil) {
        self.id = id
        self.glyph = glyph
        self.title = title
        self.detail = detail
        self.problem = problem
        self.button = button
    }

    static let everythingWorks = "fine"
    static let noRepository = "empty"

    /// A state of the whole panel, such as a stopped service. It changes everything below it, so it never waits.
    var showsAtOnce: Bool {
        problem.map { $0.severity == .critical } ?? (id != Self.everythingWorks)
    }

    /// The problem in the words of the command line tool, which has more room. A solved line has only its own words.
    package var fullTitle: String { hasProblem ? problem?.title ?? title : title }
    package var fullDetail: String? { hasProblem ? problem?.detail ?? detail : detail }
    private var hasProblem: Bool { glyph != .fine && glyph != .working }
}

/// A line as the user sees it. While the pointer is over the panel, the lines keep their places: a solved line
/// says so and stays, and a new line waits. So nothing moves away under a click.
package struct HeldLine: Equatable, Identifiable {
    package var line: PanelLine
    /// The line as it was when its problem still existed. The solved line takes as much room as this one.
    package var solvedFrom: PanelLine?
    package var id: String { line.id }

    /// The lines to show now.
    ///
    /// - Parameters:
    ///   - now: The lines as they are in the store, the headline first.
    ///   - shown: What the user saw last.
    ///   - isHeld: The pointer is over the panel.
    ///   - isExpected: The user has just asked for this line, for example with a pause. It does not wait.
    ///   - solved: The words for a line whose problem is gone. Nil when the line should not stay.
    package static func next(_ now: [PanelLine], after shown: [HeldLine], isHeld: Bool, isExpected: (PanelLine) -> Bool,
                             solved: (PanelLine) -> PanelLine?) -> [HeldLine] {
        let fresh = now.map { HeldLine(line: $0) }
        guard isHeld, let before = shown.first?.line, !before.showsAtOnce, now.first?.showsAtOnce == false else { return fresh }
        var new = now
        let kept = shown.compactMap { old -> HeldLine? in
            if let index = new.firstIndex(where: { $0.id == old.id }) { return HeldLine(line: new.remove(at: index)) }
            guard old.solvedFrom == nil, old.line.problem != nil else { return old }
            return solved(old.line).map { HeldLine(line: $0, solvedFrom: old.line) }
        }
        let expected = new.filter(isExpected).map { HeldLine(line: $0) }
        // The user has paused the last server that worked. "Everything works" must not stand above that, so the new line takes its
        // place. The lines below stay where they are.
        let isWrong = kept.first?.id == PanelLine.everythingWorks && !now.contains { $0.id == PanelLine.everythingWorks }
        let held = isWrong && !expected.isEmpty ? expected + kept.dropFirst() : kept + expected
        return held.isEmpty ? fresh : held
    }
}
