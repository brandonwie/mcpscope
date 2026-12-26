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
    /// How long the server took. Nil when the request never reached it.
    public let duration: String?
    /// The error in words for a person, and below them its text. Nil when there was none.
    public let error: String?
    /// The columns and the error, ready for a search.
    private let searchText: String

    /// - Parameter names: The names of the servers in the catalog by their broker ID, which an event has.
    public init(_ event: ActivityEvent, names: [String: String]) {
        self.event = event
        let gateway = "gateway:"
        if event.server.hasPrefix(gateway) {
            (server, repo) = ("Gateway", event.repo ?? String(event.server.dropFirst(gateway.count)))
        } else if event.isFileUpdate {
            // Older services put the repository into the place of the server.
            (server, repo) = ("MCPScope", event.repo ?? event.server)
        } else {
            (server, repo) = (names[event.server] ?? event.server, event.repo)
        }
        request = RequestWords.request(of: event)
        let ending = RequestWords.ending(of: event, server: server)
        (result, glyph) = (ending.words, ending.glyph)
        duration = ending.isRefusal ? nil : RequestWords.duration(event.latencyMS)
        error = Self.wholeError(of: event)
        searchText = Self.searchable([server, request, event.method, repo, result, error].compactMap { $0 }.joined(separator: "\n"))
    }

    public var isProblem: Bool { event.isProblem }

    /// The texts of MCPScope itself have the words for a person already.
    private static func wholeError(of event: ActivityEvent) -> String? {
        guard let error = event.error, !error.isEmpty else { return nil }
        guard let reason = RequestWords.reason(of: event), !error.contains(reason) else { return error }
        return "\(reason)\n\(error)"
    }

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

    /// The row as one sentence for VoiceOver.
    public var sentence: String {
        let place = repo.map { " in \($0)" } ?? ""
        return ["\(Self.time(event.time)): \(server), \(request)\(place)", result ?? "Answered", duration].compactMap { $0 }.joined(separator: ", ")
    }

    /// Everything about the request, for the clipboard.
    public var report: String {
        var lines = ["Time: \(event.time.formatted(.iso8601))", "Server: \(server)", "Request: \([event.method, event.tool].compactMap { $0 }.joined(separator: " "))"]
        if let repo { lines.append("Repository: \(repo)") }
        lines.append("Result: \(result ?? "Answered")")
        if let duration { lines.append("Duration: \(duration)") }
        if let error { lines.append("Error: \(error)") }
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

extension ActivityEvent {
    /// MCPScope itself has updated the config files of a worktree. No agent has asked for anything.
    var isFileUpdate: Bool { method == "worktree/sync" }
}

extension AppStore {
    /// The names of the servers by the ID that a request has.
    var namesByBrokerID: [String: String] {
        Dictionary(servers.map { ($0.brokerKey, $0.name) }) { first, _ in first }
    }

    /// The requests to one server. Servers with the same account have the same requests, because the service sees only
    /// the account. An update of files is no request, and it has a repository in the place of the server, which can have the
    /// name of one.
    public func requests(_ events: [ActivityEvent], to server: String) -> [ActivityEvent] {
        let id = self.server(server)?.brokerKey ?? server
        return events.filter { $0.server == id && !$0.isFileUpdate }
    }
}
