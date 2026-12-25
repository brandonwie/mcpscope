import Foundation

/// Which columns the table of the servers has, and how wide each of them is.
///
/// The names of the repositories have to stay apart, because a click in the wrong column switches the wrong repository.
/// A heading that is too long loses its middle. When that is not enough, the columns that the inspector repeats go away,
/// and at last one column with names replaces the checkboxes.
public struct ServerColumns: Equatable, Sendable {
    public enum Kind: Hashable, Sendable {
        case server, state, type, tools, usedBy
        /// The checkboxes of a repository.
        case repo(String)
    }

    public struct Column: Identifiable, Equatable, Sendable {
        public var id: Kind { kind }
        public let kind: Kind
        public fileprivate(set) var width: CGFloat
    }

    /// The column that the user sorts by. Its heading is bold and has an arrow, and so it needs more room.
    public struct Sorted: Sendable {
        let kind: Kind
        let width: CGFloat

        public init(_ kind: Kind, needs width: CGFloat) { (self.kind, self.width) = (kind, width) }
    }

    public let all: [Column]
    /// The room between two columns.
    public let spacing: CGFloat

    /// More checkboxes than this do not fit beside the inspector.
    private static let mostRepos = 6
    /// The table keeps this much free at its left and its right edge together.
    private static let edges: CGFloat = 26
    /// Shorter headings than this say too little. With it six repositories fit into the normal window, also beside a
    /// scroll bar.
    private static let leastHeading: CGFloat = 58
    /// The room for a checkbox and its progress.
    private static let leastBox: CGFloat = 40
    /// The room for a list of repositories.
    private static let leastNames: CGFloat = 100
    /// The room for the longest word of a state. There is a shorter word for each that does not fit into the least room.
    /// The column does not wait until a server has such a state, because then all the others would move.
    private static let longState: CGFloat = 170
    private static let shortState: CGFloat = 97
    private static let facts: [Column] = [.init(kind: .server, width: 90), .init(kind: .state, width: shortState),
                                          .init(kind: .type, width: 48), .init(kind: .tools, width: 36)]

    /// - Parameters:
    ///   - room: The width of the table.
    ///   - isFree: False before macOS 14.4. There a table cannot have a column for each repository, and the page has only
    ///     two tables to choose from.
    ///   - longestName: The width that the longest name of a server needs.
    ///   - sorted: It never changes which columns there are, because a click on a heading must not take one away.
    ///   - heading: The width that a heading needs.
    public init(room: CGFloat, repos: [String], isFree: Bool, longestName: CGFloat, sorted: Sorted? = nil, heading: (String) -> CGFloat) {
        let withoutType = Self.facts.filter { $0.kind != .type }, withoutBoth = withoutType.filter { $0.kind != .tools }
        let choices = [Self.facts] + (isFree ? [withoutType] : []) + [withoutBoth]
        if isFree, repos.count <= Self.mostRepos {
            let needs = repos.map { max(Self.leastBox, heading($0)) }
            for facts in choices {
                let rest = Self.rest(of: room, beside: facts, and: repos.count, spacing: 9)
                guard needs.map({ min($0, Self.leastHeading) }).reduce(0, +) <= rest else { continue }
                let widths = Self.share(needs, among: rest)
                guard Set(zip(repos, widths).map { Self.cut($0, to: $1, heading) }).count == repos.count else { continue }
                var plan = Plan(columns: facts + zip(repos, widths).map { .init(kind: .repo($0), width: $1) }, free: rest - widths.reduce(0, +))
                plan.widen(sorted)
                plan.widen(.server, to: min(longestName, 240))
                if plan.free >= Self.longState - Self.shortState { plan.widen(.state, to: Self.longState) }
                let each = (plan.free / CGFloat(plan.columns.count)).rounded(.down)
                all = plan.columns.map { .init(kind: $0.kind, width: $0.width + each) }
                spacing = 9
                return
            }
        }
        let rests = choices.map { Self.rest(of: room, beside: $0, and: 1, spacing: 12) }
        let choice = rests.firstIndex { $0 >= Self.leastNames + 20 } ?? choices.count - 1
        var plan = Plan(columns: choices[choice], free: max(0, rests[choice] - Self.leastNames))
        plan.widen(sorted)
        plan.widen(.server, to: min(longestName, plan.columns[0].width + rests[choice] / 2))
        if plan.free >= Self.longState - Self.shortState + Self.leastNames { plan.widen(.state, to: Self.longState) }
        all = plan.columns + [.init(kind: .usedBy, width: (Self.leastNames + plan.free).rounded(.down))]
        spacing = 12
    }

    /// Columns, and the room that none of them has yet.
    private struct Plan {
        var columns: [Column]
        var free: CGFloat

        /// A column gets the width that it needs, or as much as there is.
        mutating func widen(_ kind: Kind, to width: CGFloat) {
            guard let i = columns.firstIndex(where: { $0.kind == kind }) else { return }
            let more = min(max(0, width - columns[i].width), free)
            columns[i].width += more
            free -= more
        }

        mutating func widen(_ sorted: Sorted?) {
            if let sorted { widen(sorted.kind, to: sorted.width) }
        }
    }

    private static func rest(of room: CGFloat, beside facts: [Column], and count: Int, spacing: CGFloat) -> CGFloat {
        room - edges - facts.map(\.width).reduce(0, +) - spacing * CGFloat(facts.count + count)
    }

    /// Gives each its need when that is possible. Else those with a small need get it, and the others share the rest.
    static func share(_ needs: [CGFloat], among room: CGFloat) -> [CGFloat] {
        var widths = needs, rest = room
        for (done, i) in needs.indices.sorted(by: { needs[$0] < needs[$1] }).enumerated() {
            widths[i] = min(needs[i], (rest / CGFloat(needs.count - done)).rounded(.down))
            rest -= widths[i]
        }
        return widths
    }

    /// A text that fits, without its middle. The end is as long as the beginning, because names that begin alike often
    /// differ there.
    public static func cut(_ text: String, to width: CGFloat, _ measure: (String) -> CGFloat) -> String {
        guard text.count > 3, measure(text) > width else { return text }
        func cut(_ letters: Int) -> String { "\(text.prefix(letters / 2))…\(text.suffix(letters - letters / 2))" }
        var (fits, tooMany) = (2, text.count)
        while tooMany - fits > 1 {
            let letters = (fits + tooMany) / 2
            if measure(cut(letters)) <= width { fits = letters } else { tooMany = letters }
        }
        return cut(fits)
    }
}
