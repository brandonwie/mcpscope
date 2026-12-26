import Foundation
import MCPScopeCore
import MCPScopeUI

// What the Servers page says, sorts and offers.
@MainActor
extension MCPScopeSmoke {
    static func checkServersAndActivity() async throws {
        let checks: [@MainActor () async throws -> Void] = [
            checkServerRows, checkServerListing, checkServerControls, checkServerKinds, checkPauseQuestion, checkServerStanding, checkServerAccount,
            checkKeyRemoval, checkRemovalQuestion, checkServiceProblem, checkKeyQuestion, checkKeyEntries, checkToolWords, checkServerColumns,
            checkShortNames, checkServerTests, checkActivityPage,
        ]
        for check in checks { try await check() }
    }

    static func server(_ store: AppStore, _ name: String) throws -> CatalogServerRow {
        guard let server = store.server(name) else { throw Failure(description: "no server \(name)") }
        return server
    }

    private static func row(_ store: AppStore, _ name: String) throws -> ServerRow {
        guard let row = store.serverRows.first(where: { $0.name == name }) else { throw Failure(description: "no row for \(name)") }
        return row
    }

    private static func checkServerRows() async throws {
        let shelf = Shelf()
        let store = await shelf.open()
        let states = Dictionary(uniqueKeysWithValues: store.serverRows.map { ($0.name, $0.state?.word) })
        try expect(states["notion"] == .some(nil) && states["linear"] == "Signed out" && states["sentry"] == "Paused" && states["figma"] == "Key missing",
                   "a word only for a server that needs one: \(states)")
        try expect(["slack", "zapier", "vercel"].allSatisfy { states[$0] == "Signs in inside each agent" }, "every remote server without MCPScope in between")
        try expect(try row(store, "slack").shortState == "Own sign-in" && row(store, "linear").shortState == nil, "a shorter word only for a long one")
        let notion = try row(store, "notion"), playwright = try row(store, "playwright")
        try expect(notion.type == "Remote" && notion.target == "https://mcp.notion.example/mcp" && notion.toolCount == 14
                   && notion.usedBy == ["api-server", "docs-site", "mobile-app", "web-app"], "a remote server: \(notion.usedBy)")
        try expect(playwright.type == "Local" && playwright.target == "npx playwright" && playwright.toolCount == nil, "a local server without a number of tools")
        try expect(try row(store, "linear").needsAttention && !row(store, "sentry").needsAttention && !row(store, "slack").needsAttention,
                   "a pause and an own sign-in are no problem")
        let order = try ["linear", "sentry", "slack", "notion"].map { try row(store, $0).urgency }
        try expect(order == order.sorted() && Set(order).count == 4, "problem, pause, own sign-in, then what works")
        try expect(notion[rankIn: "docs-site"] == 0 && playwright[rankIn: "docs-site"] == 1 && (try row(store, "slack"))[rankIn: "web-app"] == 2,
                   "on, off, and at last a server without a checkbox")

        try expect(store.users(of: notion) == "All repositories" && store.users(of: playwright) == "web-app", "who uses a server")
        // Three of four repositories: the one that MCPScope only reads is among them, and another one is not.
        shelf.repos[2]["servers"] = [[String: Any]]()
        await store.refresh().value
        try expect(try store.users(of: row(store, "notion")) == "api-server, docs-site, web-app", "not all repositories")
        shelf.repos[1]["servers"] = [[String: Any]]()
        shelf.repos[2]["servers"] = [Shelf.use("notion", on: true)]
        await store.refresh().value
        try expect(try store.users(of: row(store, "notion")) == "api-server, mobile-app, web-app", "off where MCPScope only reads")

        // No agent misses a server that is on only where MCPScope reads.
        shelf.repos = [["slug": "docs-site", "track_only": true, "servers": [Shelf.use("linear", on: true)]]]
        await store.refresh().value
        let linear = try row(store, "linear")
        try expect(linear.state?.word == "Signed out" && linear.state?.glyph == nil && !linear.needsAttention, "trouble without an alarm: \(linear)")
    }

    private static func checkServerListing() async throws {
        let shelf = Shelf()
        let store = await shelf.open(), listing = ServerListing()
        var query = ServerQuery()
        func names() -> [String] { listing.rows(of: store.serverRows, for: query).map(\.name) }

        shelf.catalog += [Shelf.remote("db10"), Shelf.remote("db2")]
        await store.refresh().value
        try expect(names().prefix(3) == ["db2", "db10", "figma"], "names in the order of people: \(names())")

        query.search = "PLAY npx"
        try expect(names() == ["playwright"], "each word in the name or the command")
        query.search = "signed"
        try expect(names() == ["linear"], "the word of the state")
        query.search = "own sign"
        try expect(names() == ["slack", "vercel", "zapier"], "the short word of the state")
        query.search = "api-ser"
        try expect(names() == ["notion"], "the servers that are on in a repository")
        query.search = ""
        query.filter = .needsAttention
        try expect(names() == ["figma", "linear"], "the servers that need the user")
        query.filter = .inUse
        try expect(!names().contains("db2") && names().contains("slack"), "the servers of any repository")

        // Another account for linear, a switch, and a removed server.
        query.filter = .needsAttention
        _ = names()
        shelf.set("linear", ["oauth_status": "authenticated"])
        shelf.catalog.removeAll { $0["name"] as? String == "figma" }
        shelf.set("db2", ["oauth_status": "header_missing", "auth_tier": "vaulted_header"])
        shelf.repos[0]["servers"] = [Shelf.use("notion", on: true), Shelf.use("db2", on: true)]
        await store.refresh().value
        try expect(names() == ["db2", "linear"], "a row that keeps its place, a new one at its place, and none for a server that is gone: \(names())")
        query.search = " "
        try expect(names() == ["db2"], "a new list after another question")

        // The order of a repository: a switch must not move its row away from the pointer.
        query = ServerQuery()
        query.order = [KeyPathComparator(\.[rankIn: "api-server"])]
        let before = names()
        try expect(before.first == "db2", "the servers of the repository first")
        shelf.repos[0]["servers"] = [Shelf.use("db2", on: false), Shelf.use("github", on: true)]
        await store.refresh().value
        try expect(names() == before, "the same places after a switch")
        query.order = [KeyPathComparator(\.[rankIn: "api-server"], order: .reverse)]
        _ = names()
        query.order = [KeyPathComparator(\.[rankIn: "api-server"])]
        try expect(names().first == "github", "the new order when the user asks again")
    }

    private static func checkServerControls() async throws {
        let shelf = Shelf()
        let store = await shelf.open()
        func controls(_ name: String) throws -> ServerControls { store.controls(of: try server(store, name)) }

        let notion = try controls("notion")
        try expect(notion.canPause && notion.canTest && notion.testObstacle == nil && notion.key == .insteadOfSignIn, "a remote server: \(notion)")
        try expect(notion.testRepos == ["api-server", "web-app"], "no test in a read-only repository or without a folder: \(notion.testRepos)")
        try expect(try controls("linear").testObstacle == "It is signed out." && controls("sentry").testObstacle == "It is paused."
                   && controls("figma").testObstacle == "Its key is missing." && controls("github").testRepos == ["web-app"], "why a test cannot pass")
        try expect(try controls("github").key == .replace && controls("figma").key == .enter, "the form for a key")

        for name in ["slack", "zapier", "vercel"] {
            let can = try controls(name)
            try expect(!can.canPause && !can.canTest && can.testRepos.isEmpty && can.key == nil && !can.canWithdrawPermission && can.permissionRepos.isEmpty,
                       "nothing to control for \(name): \(can)")
            try expect(store.server(name)?.signIn == .byAgent && store.repo("web-app").map { repo in
                repo.servers.first { $0.name == name }.map { store.hasSwitch($0, in: repo) }
            } == false, "no switch for \(name)")
        }

        for repo in store.repos where repo.isMissing || repo.isReadOnly {
            try expect(repo.servers.allSatisfy { !store.hasSwitch($0, in: repo) }, "a switch in \(repo.slug) would change nothing")
        }

        let playwright = try controls("playwright"), postgres = try controls("postgres-local"), files = try controls("files")
        try expect(playwright.canPause && !playwright.canTest && !playwright.canWithdrawPermission && playwright.permissionRepos == ["api-server", "web-app"],
                   "a command that MCPScope may not run yet: \(playwright)")
        try expect(postgres.canTest && postgres.testRepos == ["web-app"] && postgres.canWithdrawPermission && postgres.permissionRepos.isEmpty,
                   "a command that MCPScope runs: \(postgres)")
        try expect(!files.canPause && !files.canTest, "a command that only the agents run")

        shelf.isRunning = false
        await store.refresh().value
        let stopped = try controls("notion")
        try expect(stopped.serviceObstacle == "The service is not running." && stopped.testObstacle == stopped.serviceObstacle && stopped.canPause,
                   "the reason of a stopped service, and still the control")
        try expect(try controls("github").key == .enter, "a key can be entered without the service")

        shelf.isRunning = true
        shelf.repos = shelf.repos.filter { $0["slug"] as? String == "docs-site" }
        await store.refresh().value
        try expect(try controls("notion").testObstacle == "No agent gets it from MCPScope." && controls("github").testObstacle == "It is off in every repository.",
                   "on only where MCPScope reads, and off")
    }

    private static func checkServerKinds() async throws {
        let shelf = Shelf()
        let store = await shelf.open()
        func kind(_ name: String) -> String? { store.server(name).map(store.kind) }
        try expect(kind("notion") == "Remote" && kind("playwright") == "Local, each agent starts it" && kind("memory") == "Local, MCPScope starts it"
                   && kind("postgres-local") == "Local, MCPScope starts it" && kind("files") == "Local, not controlled by MCPScope", "who starts a server")
        shelf.repos[0]["servers"] = [Shelf.use("postgres-local", on: true)]
        await store.refresh().value
        try expect(kind("postgres-local") == "Local, MCPScope starts it where it is live", "live in one repository only")
    }

    private static func checkPauseQuestion() async throws {
        let shelf = Shelf()
        let store = await shelf.open()
        store.askToTestPause(of: "notion", in: "web-app")
        guard let question = store.confirmation else { throw Failure(description: "no question before the pause test") }
        try expect(question.title == "Test the pause of notion?" && question.button == "Run Test" && !question.isDestructive
                   && question.message == "MCPScope pauses notion in every repository for a few seconds and then turns it on again. "
                       + "Agents that use it at that moment get an error.", "the question: \(question.message)")
        store.cancelConfirmation()
        try expect(store.confirmation == nil && shelf.calls.isEmpty, "no test without an answer")
        store.askToTestPause(of: "notion", in: "web-app")
        store.confirmation.map(store.accept)
        try await eventually("the pause test") { shelf.calls == ["verify web-app notion pause"] && !store.connectionTest(of: "notion", in: "web-app").isLoading }
        try expect(store.connectionTest(of: "notion", in: "web-app").loadedAt != nil, "the time of the test")
    }

    /// The first line about a server. The green check stands only where somebody knows that the server works.
    private static func checkServerStanding() async throws {
        let shelf = Shelf()
        let store = await shelf.open()
        func lines(_ name: String) -> [Answer.Line] { store.answer(for: .server(name)).lines }
        func says(_ name: String, _ title: String, _ detail: String, _ glyph: StateGlyph?) throws {
            let line = lines(name)[0]
            try expect(line.title == title && line.detail == detail && line.showsGlyph == (glyph != nil) && (glyph == nil || line.glyph == glyph), "\(name): \(line)")
        }
        try expect(lines("sentry").map(\.title) == ["sentry is paused everywhere"], "a paused server does not also work")
        try says("notion", "Works", "On in api-server and web-app", .fine)
        try says("linear", "Signed out", "On in web-app", .problem)
        try says("github", "On in web-app", "MCPScope has not connected to it yet.", nil)
        try says("memory", "On in web-app", "MCPScope starts it when an agent needs it.", nil)
        try says("playwright", "On in web-app", "Each agent starts it, so MCPScope cannot tell if it works.", nil)
        shelf.set("github", ["connected": true])
        await store.refresh().value
        try says("github", "On in web-app", "MCPScope is connected to it, but has not seen its tools yet.", nil)

        // The list of problems is only about servers that an agent misses. Silence there does not mean "works".
        shelf.attention = []
        shelf.repos.removeLast()
        shelf.repos[0]["servers"] = [[String: Any]]()
        shelf.repos[1]["servers"] = [Shelf.use("notion", on: true), Shelf.use("sentry", on: true)]
        await store.refresh().value
        try says("notion", "On only in docs-site (read only) and mobile-app (folder missing)", "No agent gets it from MCPScope.", nil)
        try says("sentry", "Paused", "On only in docs-site (read only), so no agent misses it.", .paused)
        try says("linear", "Signed out", "Off in every repository, so no agent misses it.", nil)
        try says("github", "Not in use", "Off in every repository.", nil)

        // A live server cut off by a disabled gateway must not report green Works on the Servers page.
        shelf.repos = [
            ["slug": "api-server", "gateway_enabled": true, "servers": [Shelf.use("notion", on: true, "gateway")]],
            ["slug": "web-app", "gateway_enabled": false, "servers": [Shelf.use("notion", on: true, "gateway")]],
        ]
        shelf.attention = [
            ["code": "gateway_off", "severity": "warning", "title": "No agent gets notion in web-app", "repo": "web-app",
             "detail": "The gateway is off. Agents need it for live servers.",
             "command": "mcpscope toggle web-app notion on --exposure native",
             "effect": "After the command, new sessions get notion without the gateway."],
        ]
        await store.refresh().value
        let cutRow = try row(store, "notion")
        try expect(cutRow.state == ServerState("Not working", .problem) && cutRow.needsAttention,
                   "table row and Needs Attention agree with Repository: \(cutRow)")
        try says("notion", "No agent gets notion in web-app",
                 "The gateway is off. Agents need it for live servers. Choose In New Sessions below.", .problem)
        try expect(lines("notion")[0].button == nil, "no jump button when In New Sessions is right below")
        shelf.attention = []
        await store.refresh().value
        try says("notion", "No agent gets notion in web-app",
                 "The gateway is off. Agents need it for live servers. Choose In New Sessions below.", .problem)
    }

    private static func checkServerAccount() async throws {
        let shelf = Shelf()
        shelf.set("notion", ["oauth_status": "unregistered"])
        shelf.warn("notion", "restart_service")
        shelf.set("linear", ["oauth_status": "expired_somehow"])
        let store = await shelf.open()
        func why(_ name: String) throws -> String { store.whyNoAccount(of: try server(store, name)) }
        try expect(try why("notion") == "The service has not loaded this server." && !store.canSignIn(to: "notion"),
                   "no sign-in at a service that does not know the server")
        try expect(store.firstLinesOffer(.restartService, for: "notion") && !store.firstLinesOffer(.restartService, for: "linear"), "one button for a restart")
        try expect(try why("linear") == "Unknown state: expired_somehow", "a state of a newer service")

        shelf.isSlow = true
        let restart = store.restartService()
        try expect(try why("notion") == "The service is starting." && store.controls(of: server(store, "notion")).testObstacle == "The service is starting."
                   && store.whyNoRequests(to: server(store, "notion")) == "The service is starting.", "a start is not a stopped service")
        shelf.isSlow = false
        await restart.value
        shelf.isRunning = false
        await store.refresh().value
        try expect(try why("notion") == "The service is not running.", "a stopped service")
        shelf.isRunning = true
        await store.refresh().value
        try expect(try why("notion") == "The service is still loading this server.", "a service that runs, but does not know every server yet: \(try why("notion"))")
    }

    private static func checkKeyRemoval() async throws {
        let shelf = Shelf()
        let store = await shelf.open()
        store.askToRemoveKey(of: "github")
        try expect(store.confirmation?.title == "Remove the saved key for github?" && store.confirmation?.button == "Remove Key"
                   && store.confirmation?.isDestructive == true
                   && store.confirmation?.message == "MCPScope deletes the key and cannot show it again. Every repository and every agent on this Mac loses "
                       + "github until you enter a key again, unless github also has a sign-in or needs none.",
                   "the question before a key is gone: \(store.confirmation?.message ?? "")")
        store.confirmation.map(store.accept)
        try await eventually("a removed key") { shelf.calls == ["no key github"] && store.notices.last?.text == "Removed the key for github." }
        store.askToSignOut(of: "notion")
        try expect(store.confirmation?.title == "Sign out of notion?" && store.confirmation?.button == "Sign Out"
            && store.confirmation?.message.hasSuffix("can use notion with your account until you sign in again.") == true, "the question before a sign-out")
    }

    /// What agents lose with a server, and what a restore brings back: the key, but never a sign-in.
    private static func checkRemovalQuestion() async throws {
        let shelf = Shelf()
        let store = await shelf.open()
        func asks(_ name: String, _ message: String) throws {
            store.askToRemoveServer(name)
            try expect(store.confirmation?.title == "Remove \(name) from MCPScope?" && store.confirmation?.message == message,
                       "\(name): \(store.confirmation?.message ?? "no question")")
            store.cancelConfirmation()
        }
        let backup = "MCPScope makes a backup first, so you can take this back."
        try asks("notion", "It is on in api-server and web-app. Agents there lose it. MCPScope deletes its sign-in from this Mac. \(backup) You then sign in again.")
        try asks("github", "It is on in web-app. Agents there lose it. MCPScope deletes its key from this Mac. \(backup) The backup keeps the key, encrypted.")
        try asks("slack", "Each agent connects to it by itself, and MCPScope does not change that. \(backup)")
        try asks("playwright", "It is on in web-app. Agents there lose it. \(backup)")
        shelf.repos.removeLast()
        shelf.repos.removeFirst()
        await store.refresh().value
        try asks("playwright", "Off in every repository, so no agent loses it. \(backup)")
        try asks("notion", "On only in docs-site (read only) and mobile-app (folder missing), so no agent loses it. MCPScope deletes its sign-in from "
            + "this Mac. \(backup) You then sign in again.")
    }

    private static func checkServiceProblem() async throws {
        let shelf = Shelf()
        let store = await shelf.open()
        try expect(store.serviceProblem == nil && store.problemHidingServers == nil && store.canUseSettings, "a pause is no problem of the service")
        func show(_ code: String, _ action: String) async {
            shelf.attention = [["code": "server_error", "severity": "critical", "title": "t", "server": "linear", "action": "", "command": ""],
                               ["code": code, "severity": "critical", "title": "t", "action": action, "command": ""]]
            await store.refresh().value
        }
        await show("settings_damaged", "")
        try expect(store.serviceProblem?.code == "settings_damaged" && store.problemHidingServers == nil, "servers that are there are not hidden")
        try expect(store.settingsObstacle == "t." && !store.canUseSettings, "no command could connect a repository now")
        shelf.catalog = []
        await show("settings_damaged", "")
        try expect(store.problemHidingServers?.code == "settings_damaged", "why there seems to be no server")
        await show("old_data", "move_data")
        try expect(store.problemHidingServers?.buttonTitle == "Move Data…", "the servers wait in the old folder")
        for action in ["start_service", "restart_service"] {
            await show("service_offline", action)
            try expect(store.serviceProblem?.code == "service_offline" && store.problemHidingServers == nil && store.canUseSettings, "a stopped service hides no servers")
        }
    }

    /// The form asks before a key takes the place of a sign-in, and only then the tool may do it.
    private static func checkKeyQuestion() async throws {
        let shelf = Shelf()
        shelf.set("notion", ["oauth_status": "none"])
        shelf.catalog.append(Shelf.remote("datadog", ["auth_tier": "vaulted_header", "oauth_status": "header_missing", "key_headers": ["DD-API-KEY", "DD-APPLICATION-KEY"]]))
        let store = await shelf.open()
        func question(_ name: String) -> KeyQuestion { KeyQuestion(for: name, store.server(name)) }

        let linear = question("linear")
        try expect(linear.title == "Use a key for linear instead of a sign-in?" && linear.button == "Use Key" && linear.replacesSignIn
                   && linear.explanation == "The key takes the place of the sign-in for every repository and every agent. MCPScope keeps the key encrypted on "
                       + "this Mac and sends it to linear. Your agents never see it. Remove the key later to use the sign-in again.", "the question: \(linear)")
        try expect(question("figma").title == "Enter the key for figma" && question("github").title == "Replace the key for github"
                   && question("datadog").title == "Enter the keys for datadog", "a server that uses a key")
        try expect(["figma", "github", "datadog"].allSatisfy { !question($0).replacesSignIn && question($0).explanation.hasPrefix("MCPScope keeps ") },
                   "no sign-in to replace")
        // A server that lets everybody in has no sign-in to lose, and still it can want a key for more.
        try expect(question("notion").title == "Enter the key for notion" && question("notion").button == "Save Key" && question("notion").replacesSignIn,
                   "nothing to ask: \(question("notion"))")

        let works = await store.storeKey("abc", header: "X-Api-Key", for: "linear", replacesSignIn: linear.replacesSignIn).value
        try expect(works && shelf.calls == ["key linear X-Api-Key abc instead of a sign-in"] && store.notices.last?.text == "Saved the key of linear.",
                   "a key in place of a sign-in: \(shelf.calls)")
    }

    private static func checkKeyEntries() throws {
        var one = KeyEntries(headers: [])
        try expect(one.missing == "Enter the key." && one.fields.count == 1 && one.initialFocus == "" && one.prompt(for: "") == "Enter key",
                   "a header that the user can name")
        var several = KeyEntries(headers: ["X-Api-Key", "X-Application-Key"])
        try expect(several.initialFocus == "X-Api-Key" && several.prompt(for: "X-Api-Key") == "Enter key", "first focus and prompt on multi-key form")
        several["X-Api-Key"] = "abc"
        several.markSaved(("X-Api-Key", "abc"))
        try expect(several.prompt(for: "X-Api-Key") == "Saved" && several.prompt(for: "X-Application-Key") == "Enter key", "saved prompt stays distinct")
        one[""] = " abc\n"
        try expect(one.hint != nil && one.missing == nil, "a hint for a key without Bearer")
        one.newHeader = " X-API-Key "
        let first = try value(of: one.entered.first)
        try expect(first == ("X-API-Key", "abc") && one.entered.count == 1 && one[""] == " abc\n", "a key without its spaces, which stays until it is saved")
        one.markSaved(first)
        try expect(one[""].isEmpty && one.entered.isEmpty, "a key that is saved leaves the form")
        one.newHeader = " "
        try expect(one.missing == "Enter the name of the header.", "no key without a header")

        var two = KeyEntries(headers: ["DD-API-KEY", "DD-APPLICATION-KEY"])
        try expect(two.missing == "Enter a key.", "at least one of two keys")
        two["DD-APPLICATION-KEY"] = "second"
        try expect(two.missing == nil && two.entered.map(\.header) == ["DD-APPLICATION-KEY"], "an empty field changes nothing")
        (two["DD-API-KEY"], two["DD-APPLICATION-KEY"]) = ("a", "b")
        let both = two.entered
        try expect(both.map(\.key) == ["a", "b"], "one key after the other")
        // The first one is saved, and the second one fails.
        two.markSaved(both[0])
        try expect(two.saved == ["DD-API-KEY"] && two["DD-API-KEY"].isEmpty && two["DD-APPLICATION-KEY"] == "b" && two.missing == nil, "a second try for the other key")
        two["DD-APPLICATION-KEY"] = "c"
        two.markSaved(both[1])
        try expect(two["DD-APPLICATION-KEY"] == "c" && two.entered.map(\.key) == ["c"], "what the user has typed meanwhile")
        // The first key is saved while the user types the second one, and the form stays open with that.
        two = KeyEntries(headers: ["DD-API-KEY", "DD-APPLICATION-KEY"])
        two["DD-API-KEY"] = "a"
        let sent = two.entered
        two["DD-APPLICATION-KEY"] = "b"
        sent.forEach { two.markSaved($0) }
        try expect(two.entered.map(\.key) == ["b"], "a second key that is not saved yet: \(two)")
        // The same key for another header, because the user has seen a mistake in the name.
        one = KeyEntries(headers: [])
        one[""] = "abc"
        let old = try value(of: one.entered.first)
        one.newHeader = "X-API-Key"
        one.markSaved(old)
        try expect(one.entered.map(\.header) == ["X-API-Key"], "a header that has no key yet: \(one)")

        try expect(KeyHint.text(header: "authorization ", key: "abc") != nil && KeyHint.text(header: "Authorization", key: "Bearer abc") == nil
                   && KeyHint.text(header: "X-API-Key", key: "abc") == nil && KeyHint.text(header: "Authorization", key: "") == nil, "a hint only when it can help")
    }
}
