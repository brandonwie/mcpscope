import Foundation
import MCPScopeCore
import MCPScopeUI

// What the Activity page says, finds and holds.
@MainActor
extension MCPScopeSmoke {
    static func checkActivityPage() async throws {
        try checkRequestWords()
        try checkRequestErrors()
        try checkRequestTimes()
        try checkRequestSearch()
        try checkRequestRows()
        try checkRequestFeed()
        try await checkRequestsOfServers()
    }

    private static func event(_ more: [String: Any] = [:], at time: String = "2026-01-02T03:04:05Z") throws -> ActivityEvent {
        let json: [String: Any] = ["timestamp": time, "server": "notion-id", "repo": "web-app", "method": "tools/call", "tool": "search",
                                   "cache_status": "MISS", "status_code": 200, "latency_ms": 412]
        return try JSONDecoder().decode(ActivityEvent.self, from: JSONSerialization.data(withJSONObject: json.merging(more) { $1 }))
    }

    private static func request(_ more: [String: Any] = [:]) throws -> RequestRow { RequestRow(try event(more), names: ["notion-id": "notion"]) }

    private static func checkRequestWords() throws {
        let plain = try request()
        try expect(plain.server == "notion" && plain.request == "search" && plain.repo == "web-app" && plain.result == nil && plain.glyph == nil
                   && plain.duration == "412 ms" && !plain.isProblem, "a request that got its answer: \(plain)")
        try expect(try request(["server": "old"]).server == "old", "a server that is no longer in the catalog")
        try expect(try request(["cache_status": "HIT"]).result == "From cache" && request(["cache_status": "COALESCED"]).result == "Shared answer", "the cache")
        try expect(try request(["tool": "", "method": "tools/list"]).request == "List of tools" && request(["tool": "", "method": "ping"]).request == "ping",
                   "words for a method, and the method when there are none")

        let live = try request(["server": "gateway:web-app", "repo": "", "method": "gateway/mcpscope_list", "tool": ""])
        try expect(live.server == "Gateway" && live.repo == "web-app" && live.request == "List of live servers", "a question to the gateway: \(live)")
        let sync = try request(["server": "web-app", "repo": "", "method": "worktree/sync", "tool": "2 attachment(s) updated"])
        try expect(sync.server == "MCPScope" && sync.repo == "web-app" && sync.request == "Update of worktree files", "work of MCPScope itself: \(sync)")

        for (reason, words, glyph) in [("paused", "Blocked: paused", StateGlyph.paused), ("off", "Blocked: off", nil),
                                       ("signed_out", "Blocked: signed out", .problem), ("key_missing", "Blocked: key missing", .problem), ("new", "Blocked", .problem)] {
            let row = try request(["blocked": reason, "status_code": 503, "error": "MCPScope: no", "latency_ms": 0])
            try expect(row.result == words && row.glyph == glyph && row.isProblem && row.duration == nil, "the reason \(reason): \(row)")
        }
        let report = try request(["error": "HTTP 502 from the server", "status_code": 502]).report
        try expect(report.contains("Server: notion") && report.contains("Request: tools/call search") && report.contains("Duration: 412 ms")
                   && report.hasSuffix("Error: HTTP 502 from the server"), "everything for Copy: \(report)")
    }

    private static func checkRequestErrors() throws {
        let texts = [
            "Post \"https://mcp.notion.example\": context canceled": "Cancelled by the agent",
            "server \"notion\" was disabled or revoked while calling search": "Turned off meanwhile",
            "MCPScope: server \"notion\" is currently disabled. Re-enable it in MCPScope.": "Blocked: off or paused",
            "MCPScope: server \"notion\" is routed through the Plane B gateway (mcpscope)": "Blocked: live through the gateway",
            "MCPScope: server \"notion\" requires sign-in. Open MCPScope in your menu bar -> Accounts -> Sign In.": "Signed out",
            "oauth sign-in required": "Signed out",
            "upstream rejected OAuth token": "Signed out",
            "server \"notion\" is missing a vaulted header secret": "Key missing",
            "upstream rejected vaulted header": "Key not accepted",
            "context deadline exceeded": "No answer in time",
            "connect ETIMEDOUT 203.0.113.7:443": "No answer in time",
            "dial tcp: lookup mcp.notion.example: no such host": "Not reachable",
            "Post \"https://mcp.notion.example\": EOF": "Not reachable",
            "upstream answered HTTP 429 Too Many Requests": "Too many requests (HTTP 429)",
            "upstream answered HTTP 403": "Not allowed (HTTP 403)",
            "HTTP request failed: HTTP 502": "Failed (HTTP 502)",
            "MCPScope: tool search\n  is unknown": "tool search is unknown",
        ]
        for (error, words) in texts {
            // Nearly every failure has the status 200, because the answer itself is one of the protocol.
            let row = try request(["error": error])
            try expect(row.result == words && row.glyph == .problem && row.isProblem, "\(error) as \(words): \(row.result ?? "nothing")")
        }
        try expect(try request(["status_code": 504]).result == "No answer in time (HTTP 504)", "only a number")
    }

    private static func checkRequestTimes() throws {
        let times: [(Int64, String)] = [(0, "< 1 ms"), (999, "999 ms"), (2_310, "2.3 s"), (59_940, "59.9 s"), (61_000, "1 min 1 s")]
        for (milliseconds, words) in times {
            let text = try request(["latency_ms": milliseconds]).duration
            try expect(text == words || text == words.replacingOccurrences(of: ".", with: ","), "\(milliseconds) ms as \(words): \(text ?? "nothing")")
        }
        let calendar = Calendar.current, noon = calendar.date(bySettingHour: 12, minute: 34, second: 56, of: .now)!
        let older = RequestRow.time(calendar.date(byAdding: .day, value: -1, to: noon)!)
        let day = "\(calendar.component(.day, from: calendar.date(byAdding: .day, value: -1, to: noon)!))"
        try expect(RequestRow.time(noon).contains("56") && !RequestRow.time(noon, seconds: false).contains("56"), "the seconds of a time from today")
        try expect(older.contains(day) && older.contains("34") && !older.contains("56"), "the day instead of the seconds when it was not today: \(older)")
    }

    private static func checkRequestSearch() throws {
        let row = try request(["error": "HTTP 502 Bad Gateway", "status_code": 502])
        try expect(["", " ", "NOTION", "web sea", "tools/call", "gateway failed"].allSatisfy(row.matches), "each word in any column or in the error")
        try expect(!row.matches("notion linear"), "no row when one word is missing")
        try expect(try request(["tool": "café"]).matches("CAFE"), "letters without their accents")
    }

    private static func checkRequestRows() throws {
        let rows = RequestRows(), first = try event(), second = try event(at: "2026-01-02T03:04:06Z")
        _ = rows.rows(for: [first], names: ["notion-id": "notion"])
        let both = rows.rows(for: [second, first], names: ["notion-id": "notion"])
        try expect(both.map(\.event) == [second, first] && both[1].server == "notion" && rows.made == 2, "each row only once: \(rows.made)")
        try expect(rows.rows(for: [first], names: ["notion-id": "wiki"])[0].server == "wiki", "the new name of a server")
    }

    private static func checkRequestFeed() throws {
        func events(_ seconds: Range<Int>) throws -> [ActivityEvent] {
            try seconds.reversed().map { try event(at: Date(timeIntervalSince1970: Double($0)).formatted(.iso8601)) }
        }
        var feed = RequestFeed()
        let first = try events(0 ..< 10), more = try events(0 ..< 15)
        try expect(feed.shown(of: more) == more && feed.waiting(of: more).isEmpty, "a list that follows the log")
        feed.hold(first)
        feed.hold(more)
        try expect(feed.shown(of: more) == first && feed.waiting(of: more) == Array(more.prefix(5)), "five new requests wait")
        let full = try events(100 ..< 600)
        try expect(feed.shown(of: full) == first && feed.waiting(of: full).count == 500, "the list stays when the log has dropped all of it")
        feed.bringIn(more)
        try expect(feed.shown(of: full) == more && !feed.waiting(of: full).isEmpty, "the new ones come in, and later ones wait again")
        feed.release()
        feed.bringIn(more)
        try expect(feed.shown(of: full) == full, "the list follows the log again")
    }

    private static func checkRequestsOfServers() async throws {
        let shelf = Shelf()
        shelf.catalog.append(Shelf.remote("notion-work", ["broker_id": "notion-id"]))
        let store = await shelf.open()
        let events = [try event(), try event(["server": "linear"]), try event(["server": "old"])]
        func count(_ server: String) -> Int { store.requests(events, to: server).count }
        try expect(count("notion") == 1 && count("notion-work") == 1, "two servers with one account have the same requests")
        try expect(count("linear") == 1 && count("old") == 1 && count("sentry") == 0, "also for a server that is no longer in the catalog")

        func why(_ name: String) -> String? { store.server(name).map(store.whyNoRequests) }
        try expect(why("notion") == "Reading the last requests…", "no claim before the first answer: \(why("notion") ?? "")")
        shelf.activityFails = true
        await store.loadActivity().value
        try expect(why("notion") == "MCPScope could not read the last requests: no answer in time", "a list that nobody could read: \(why("notion") ?? "")")
        shelf.activityFails = false
        await store.loadActivity().value
        try expect(why("notion") == "None of the last requests went to it.", "only what the list can tell")
        try expect(why("playwright")?.hasPrefix("Each agent starts") == true, "a local server of the agents never shows its requests")
        shelf.isRunning = false
        await store.refresh().value
        try expect(why("notion") == "The service is not running.", "no promise about a stopped service")
    }
}
