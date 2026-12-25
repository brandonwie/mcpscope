import Foundation

/// One request that an agent sent through MCPScope. It never holds tokens or arguments.
public struct ActivityEvent: Decodable, Equatable, Identifiable, Sendable {
    /// Built from the content, so that an event in the recent list and in the live stream counts once.
    public let id: String
    public let time: Date
    /// The broker ID of the server (`ServerFacts.brokerKey`). Most often this is also its name.
    public let server: String
    /// The slug of the repo that the agent works in. Nil when the service cannot tell.
    public let repo: String?
    /// The MCP method, for example `tools/call`.
    public let method: String
    public let tool: String?
    /// For example `HIT`, `MISS`, `BYPASS` or `SKIP`.
    public let cacheStatus: String?
    public let statusCode: Int
    public let latencyMS: Int64
    public let error: String?
    /// The error in words for a person. Nil from a service that has none.
    public let reason: String?
    /// Why MCPScope itself refused the request: `paused`, `off`, `signed_out` or `key_missing`. Nil when it
    /// went on to the server.
    public let blocked: String?

    public var isCacheHit: Bool { cacheStatus?.uppercased().hasPrefix("HIT") ?? false }
    public var failed: Bool { statusCode >= 400 || !(error ?? "").isEmpty }

    enum CodingKeys: String, CodingKey {
        case server, repo, method, tool, error, reason, blocked
        case time = "timestamp"
        case cacheStatus = "cache_status"
        case statusCode = "status_code"
        case latencyMS = "latency_ms"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        let timestamp = try c.decode(String.self, forKey: .time)
        guard let time = Date(goTimestamp: timestamp) else {
            throw DecodingError.dataCorruptedError(forKey: .time, in: c, debugDescription: "not a time: \(timestamp)")
        }
        self.time = time
        server = try c.decode(String.self, forKey: .server)
        repo = try c.decodeIfPresent(String.self, forKey: .repo).flatMap { $0.isEmpty ? nil : $0 }
        method = try c.decode(String.self, forKey: .method)
        tool = try c.decodeIfPresent(String.self, forKey: .tool)
        cacheStatus = try c.decodeIfPresent(String.self, forKey: .cacheStatus)
        statusCode = try c.decodeIfPresent(Int.self, forKey: .statusCode) ?? 0
        latencyMS = try c.decodeIfPresent(Int64.self, forKey: .latencyMS) ?? 0
        error = try c.decodeIfPresent(String.self, forKey: .error)
        reason = try c.decodeIfPresent(String.self, forKey: .reason).flatMap { $0.isEmpty ? nil : $0 }
        blocked = try c.decodeIfPresent(String.self, forKey: .blocked).flatMap { $0.isEmpty ? nil : $0 }
        id = [timestamp, server, method, tool ?? "", String(latencyMS)].joined(separator: "|")
    }
}

/// The daemon that answers the event stream.
public struct DaemonInfo: Equatable, Sendable {
    public let instanceID: String
    public let revision: UInt64
    public let version: String?
    public let commit: String?

    public init(instanceID: String, revision: UInt64, version: String? = nil, commit: String? = nil) {
        self.instanceID = instanceID
        self.revision = revision
        self.version = version
        self.commit = commit
    }
}

/// What `Backend.events()` reports.
public enum StreamEvent: Equatable, Sendable {
    /// A daemon answers. What was known before this can be out of date.
    case hello(DaemonInfo)
    /// The status has changed. `topics` is only a hint about which part of it.
    case change(revision: UInt64, topics: [String])
    case activity(ActivityEvent)
    /// The listener runs, but no daemon answers. A `hello` follows when it is back.
    case offline(String)
    /// The listener itself ended. A new one starts after a pause.
    case interrupted(String)
    /// This CLI has no event stream. Nothing follows.
    case unsupported

    /// Reads one line of `mcpscope events --json`. Nil for text and for event types this app does not know.
    public init?(jsonLine line: Data) {
        struct Wire: Decodable {
            let type: String
            let revision: UInt64?
            let instance_id: String?
            let version: String?
            let commit: String?
            let topics: [String]
            let activity: ActivityEvent?
            let error: String?
        }
        guard let wire = try? JSONDecoder().decode(Wire.self, from: line) else { return nil }
        switch wire.type {
        case "hello":
            self = .hello(DaemonInfo(instanceID: wire.instance_id ?? "", revision: wire.revision ?? 0,
                                     version: wire.version, commit: wire.commit))
        case "change":
            self = .change(revision: wire.revision ?? 0, topics: wire.topics)
        case "activity":
            guard let activity = wire.activity else { return nil }
            self = .activity(activity)
        case "offline":
            self = .offline(wire.error ?? "")
        default:
            return nil
        }
    }
}
