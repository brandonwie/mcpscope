import Foundation
import MCPScopeCore

/// One request of an agent in words for people. `RequestRows` keeps the rows, because the words take time.
public struct RequestRow: Identifiable, Equatable, Sendable {
    public var id: String { event.id }
    public let event: ActivityEvent
    /// The name of the server in the catalog. The service also reports work that belongs to no server.
    public let server: String
    public let repo: String?
    /// What the agent asked for.
    public let request: String
    /// How it ended, in a few words. Nil when the server simply answered.
    public let result: String?
    public let glyph: StateGlyph?
    /// The columns and the error, ready for a search.
    private let searchText: String

    /// - Parameter names: The names of the servers in the catalog by their broker ID, which an event has.
    public init(_ event: ActivityEvent, names: [String: String]) {
        self.event = event
        let gateway = "gateway:"
        if event.server.hasPrefix(gateway) {
            (server, repo) = ("Gateway", event.repo ?? String(event.server.dropFirst(gateway.count)))
        } else if event.method == "worktree/sync" {
            // Older services put the repository into the place of the server.
            (server, repo) = ("MCPScope", event.repo ?? event.server)
        } else {
            (server, repo) = (names[event.server] ?? event.server, event.repo)
        }
        request = RequestWords.request(of: event)
        (result, glyph) = RequestWords.ending(of: event)
        searchText = Self.searchable([server, request, event.method, repo, result, event.error].compactMap { $0 }.joined(separator: "\n"))
    }

    /// How long the server took. Nil when the request never reached it.
    public var duration: String? { event.blocked == nil ? RequestWords.duration(event.latencyMS) : nil }

    /// True when the agent did not get what it asked for. That includes a request that a pause has stopped: it is no
    /// fault, but it is what somebody looks for who wonders why an agent cannot use a server.
    public var isProblem: Bool { event.failed || event.blocked != nil }

    /// - Parameter search: Each of its words must be in one of the columns or in the error.
    public func matches(_ search: String) -> Bool {
        search.isEmpty || Self.searchable(search).split(whereSeparator: \.isWhitespace).allSatisfy { searchText.contains($0) }
    }

    private static func searchable(_ text: String) -> String {
        text.folding(options: [.caseInsensitive, .diacriticInsensitive, .widthInsensitive], locale: .current)
    }

    /// The time alone, or the day with a shorter time when it was not today.
    public static func time(_ date: Date, seconds: Bool = true, calendar: Calendar = .current) -> String {
        calendar.isDateInToday(date) ? date.formatted(date: .omitted, time: seconds ? .standard : .shortened)
            : date.formatted(.dateTime.day().month(.abbreviated).hour().minute())
    }

    /// Everything about the request, for the clipboard.
    public var report: String {
        var lines = ["Time: \(event.time.formatted(.iso8601))", "Server: \(server)", "Request: \([event.method, event.tool].compactMap { $0 }.joined(separator: " "))"]
        if let repo { lines.append("Repository: \(repo)") }
        lines.append("Result: \(result ?? "Answered")")
        if let duration { lines.append("Duration: \(duration)") }
        if let error = event.error, !error.isEmpty { lines.append("Error: \(error)") }
        return lines.joined(separator: "\n")
    }
}

/// The rows of the requests. Each letter of a search and each new request build the list again, and nearly all of its
/// requests were there before. So a row is made only once.
@MainActor
public final class RequestRows {
    private var names: [String: String] = [:]
    private var rows: [RequestRow.ID: RequestRow] = [:]
    /// How many rows it has made. For a check.
    public private(set) var made = 0

    public init() {}

    public func rows(for events: [ActivityEvent], names: [String: String]) -> [RequestRow] {
        // Another name changes the words. Old requests leave the list one after the other, so all go at once now and then.
        if names != self.names || rows.count > 4 * ActivityLog.limit { (self.names, rows) = (names, [:]) }
        return events.map { event in
            if let row = rows[event.id] { return row }
            let row = RequestRow(event, names: names)
            rows[event.id] = row
            made += 1
            return row
        }
    }
}

extension AppStore {
    /// The names of the servers by the ID that a request has.
    var namesByBrokerID: [String: String] {
        Dictionary(servers.map { ($0.brokerKey, $0.name) }) { first, _ in first }
    }

    /// The requests to one server. Servers with the same account have the same requests, because the service sees only
    /// the account.
    public func requests(_ events: [ActivityEvent], to server: String) -> [ActivityEvent] {
        let id = self.server(server)?.brokerKey ?? server
        return events.filter { $0.server == id }
    }
}
