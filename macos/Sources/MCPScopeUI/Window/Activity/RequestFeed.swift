import MCPScopeCore

/// The requests that the table shows.
///
/// New requests come in at the top. While the user reads further down or has selected a request, they wait, so that
/// nothing moves away under the pointer. The held list is kept here and not only marked in the log: the log drops its
/// oldest requests, and a busy hour must not empty the list that somebody reads.
public struct RequestFeed: Equatable, Sendable {
    private var held: [ActivityEvent]?

    public init() {}

    public func shown(of all: [ActivityEvent]) -> [ActivityEvent] { held ?? all }

    /// The requests that wait, newest first.
    public func waiting(of all: [ActivityEvent]) -> [ActivityEvent] {
        guard let held else { return [] }
        let known = Set(held.map(\.id))
        return all.filter { !known.contains($0.id) }
    }

    /// Keeps the list as it is now. A list that is held already stays the same.
    public mutating func hold(_ all: [ActivityEvent]) { held = held ?? all }

    /// Shows all requests, also the ones that come from now on.
    public mutating func release() { held = nil }

    /// Shows all requests that are there now, and lets later ones wait again when the user still reads.
    public mutating func bringIn(_ all: [ActivityEvent]) {
        if held != nil { held = all }
    }
}
