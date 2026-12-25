import Foundation
import MCPScopeCore

/// `Sample` with other facts, for a picture of a state that is rare.
@MainActor
final class EditedSample: PartialBackend {
    /// The parts of the state that a picture changes.
    struct State {
        var catalog: [[String: Any]]
        var repos: [[String: Any]]
        var attention: [[String: Any]] = []

        /// Changes a server in the catalog and in each repository.
        mutating func set(_ server: String, _ facts: [String: Any]) {
            func change(_ rows: [[String: Any]]) -> [[String: Any]] { rows.map { $0["name"] as? String == server ? $0.merging(facts) { $1 } : $0 } }
            catalog = change(catalog)
            repos = repos.map { $0.merging(["servers": change(EditedSample.rows($0["servers"]))]) { $1 } }
        }

        mutating func set(repo: String, _ facts: [String: Any]) {
            repos = repos.map { $0["slug"] as? String == repo ? $0.merging(facts) { $1 } : $0 }
        }

        /// Leaves the servers on in this repository only.
        mutating func use(_ servers: [String], onlyIn repo: String) {
            repos = repos.map { row in
                let others = EditedSample.rows(row["servers"]).filter { !servers.contains($0["name"] as? String ?? "") }
                let these = catalog.filter { servers.contains($0["name"] as? String ?? "") }.map { $0.merging(["enabled": true, "exposure": "native"]) { $1 } }
                return row.merging(["servers": row["slug"] as? String == repo ? others + these : others]) { $1 }
            }
            for server in servers { set(server, ["used_by": [repo]]) }
        }

        /// The same repositories under other names, and as many as there are names.
        mutating func rename(repos names: [String]) {
            repos = names.enumerated().map { index, name in repos[index % repos.count].merging(["slug": name, "path": "$HOME/dev/\(name)"]) { $1 } }
        }

        mutating func warn(_ server: String, _ title: String, _ detail: String, _ action: String) {
            attention.append(["code": "server_error", "severity": "warning", "title": title, "server": server, "detail": detail, "action": action, "command": ""])
        }
    }

    /// The service does not come up again after a restart.
    var hangsAtStart = false
    /// The service does not answer yet when the store looks for the first time.
    var hasJustStarted = false
    private var looks = 0
    /// Half of the requests are from yesterday.
    var hasOldRequests = false
    private let sample: Sample
    private let edit: @MainActor (inout State) -> Void

    init(_ mood: Sample.Mood = .fine, _ edit: @escaping @MainActor (inout State) -> Void = { _ in }) {
        (sample, self.edit) = (Sample(mood), edit)
    }

    func status() async throws -> StatusSnapshot {
        looks += 1
        return try changed(await sample.status()) { json in
            if hasJustStarted, looks == 1 { json["broker_reachable"] = false }
            var state = State(catalog: Self.rows(json["catalog"]), repos: Self.rows(json["repos"]))
            edit(&state)
            (json["catalog"], json["repos"], json["attention"]) = (state.catalog, state.repos, state.attention)
        }
    }

    func activity() async throws -> [ActivityEvent] {
        let events = try await sample.activity().sorted { $0.time > $1.time }
        guard hasOldRequests else { return events }
        return try events.prefix(8) + events.dropFirst(8).map { event in
            let json: [String: Any] = [
                "timestamp": ISO8601DateFormatter().string(from: event.time.addingTimeInterval(-86_400)), "server": event.server, "repo": event.repo ?? "",
                "method": event.method, "tool": event.tool ?? "", "cache_status": event.cacheStatus ?? "", "status_code": event.statusCode, "latency_ms": event.latencyMS,
                "error": event.error ?? "",
            ]
            return try JSONDecoder().decode(ActivityEvent.self, from: JSONSerialization.data(withJSONObject: json))
        }
    }

    func loginBroker(server: String) async throws -> LoginStart { LoginStart(authURL: nil, browserOpened: true) }

    /// Without this the store would look for a service of the app, and not for the one in the background.
    func serviceStatus() async throws -> ServiceStatus { try await sample.serviceStatus() }

    func restartService() async throws -> ServiceStatus {
        while hangsAtStart, !Task.isCancelled { try? await Task.sleep(for: .seconds(1)) }
        throw CommandUnavailable()
    }

    nonisolated static func rows(_ value: Any?) -> [[String: Any]] { value as? [[String: Any]] ?? [] }
}

/// The same value with a change in its JSON.
func changed<T: Codable>(_ value: T, _ edit: (inout [String: Any]) -> Void) throws -> T {
    var json = try JSONSerialization.jsonObject(with: JSONEncoder().encode(value)) as? [String: Any] ?? [:]
    edit(&json)
    return try JSONDecoder().decode(T.self, from: JSONSerialization.data(withJSONObject: json))
}
