import Foundation
import MCPScopeCore
import MCPScopeUI

// What the tool finds out about a folder besides its own work: the access token can get out of it, somebody else writes it too,
// or nobody can connect it. The real tool says it here, and the pages have words and a way out for each.
@MainActor
extension MCPScopeSmoke {
    /// A word that only the tool knows stands on no page, and a check that the app does not know is there with its own text.
    static func checkWordsOfTool() async throws {
        let cli = PageBackend(), store = await makePageStore(cli)
        cli.state.signedOut = []
        cli.state.revision += 1
        await store.refresh().value
        for name in ["render.lost", "render.left", "render.published", "render.two_writers", "change.stopped", "codex.servers", "codex.start", "a.new_check"] {
            let check: DoctorCheck = try decode(#"{"name": "\#(name)", "status": "odd", "detail": "x"}"#)
            try expect(check.result == .warning && !check.title.contains(name) && check.title.first?.isUppercase == true, "a title for \(name): \(check.title)")
        }
        let stopped: DoctorCheck = try decode(#"{"name": "change.stopped", "status": "warn", "detail": "a change was stopped in the middle"}"#)
        try expect(stopped.title == "A change did not finish", "a title for change.stopped: \(stopped.title)")
        cli.checks = [("a.new_check", "warn", "one", "The first reason: one.", "Do this."), ("a.new_check", "warn", "two", "The second reason: two.", ""),
                      ("change.stopped", "warn", "a change was stopped in the middle", "The last change of ~/web-app was stopped in the middle.",
                       "Take it back with: mcpscope restore b-web"),
                      ("change.stopped", "warn", "a change was stopped in the middle", "The last change of ~/docs-site was stopped in the middle.",
                       "Take it back with: mcpscope restore b-docs"),
                      ("codex.servers", "fail", "one", "Codex does not start in web-app.", "Repair it with: codex mcp remove linear"),
                      ("codex.servers", "fail", "two", "Codex does not start in docs-site.", "Repair it with: codex mcp remove notion"),
                      ("render.drift", "warn", "x", "x", "x")]
        cli.files = [("web-app", "all", ".codex/.mcpscope-1.tmp", "drift", "a command that was stopped left this"), ("web-app", "new_agent", "x", "odd", "")]
        var found = try await findings(store)
        try expect(found.map(\.title) == ["The first reason", "The second reason", "The last change of ~/web-app was stopped in the middle",
                                          "The last change of ~/docs-site was stopped in the middle", "Codex does not start in web-app",
                                          "Codex does not start in docs-site", "1 config file is out of date"]
            && found[0].detail == "one\nDo this."
            && found[2].command == "mcpscope restore b-web" && found[3].command == "mcpscope restore b-docs"
            && found[5].command == "codex mcp remove notion", "each check, also with the name of another one: \(found)")
        try expect(Agent.name(of: "new_agent") == "New Agent", "an agent of a newer tool: \(Agent.name(of: "new_agent"))")

        // The tool leaves this file alone because of the token in it, and no agent needs it any more.
        (cli.checks, cli.files, cli.exposed) = ([("render.drift", "warn", "x", "x", "x")], [("web-app", "claude", ".mcp.json", "unchanged", "Git tracks it")],
                                                ["web-app/.mcp.json"])
        found = try await findings(store)
        try expect(found.map(\.title) == ["Git sees the access token of MCPScope in web-app"] && found[0].places.map(\.reason) == ["Git tracks it."],
                   "a file that is no good news: \(found)")

        // Without a status item, the file report itself supplies both the command and its consequence.
        let effect = "Commit the removal afterwards. Git then no longer has the file for anybody."
        cli.fileRepairs["web-app/.mcp.json"] = ("git -C ~/web-app rm --cached -f .mcp.json && mcpscope adopt ~/web-app", effect)
        cli.files = [("web-app", "claude", ".mcp.json", "refused_drift", "Git tracks a changed file")]
        found = try await findings(store)
        try expect(found.count == 1 && found[0].button == nil && found[0].command?.hasPrefix("git -C ") == true
            && found[0].detail?.hasSuffix(effect) == true, "the warning beside Copy Command: \(found)")
        cli.fileRepairs = [:]
        cli.exposed = []

        // The last copy of a damaged settings file may be the only one the user has left.
        let saved = "An earlier start over kept a damaged settings file at /tmp/settings.old. Check it for changes you need."
        cli.checks = [("manifest.validate", "fail", "missing", "There is no settings file yet. \(saved)", "Make one with: mcpscope init")]
        found = try await findings(store)
        try expect(found.contains { $0.detail?.contains(saved) == true }, "the place of the damaged copy: \(found)")

        // What a rewrite finds out besides its own work is news too.
        cli.rewrite = [
            ("web-app", "claude", ".mcp.json", "updated", ""), ("web-app", "codex", ".codex/config.toml", "unchanged", ""),
            ("web-app", "all", ".codex/.mcpscope-1.tmp", "removed", "a command that was stopped left this"),
            ("web-app", "all", "a", "lost", "this server of yours is gone: linear in .mcp.json. A backup has a copy: "
                + "`mcpscope restore 20260101T000000Z-1` puts it back, or says where it is"),
            ("docs-site", "all", "b", "hidden", "from now on Git can replace or delete it"), ("docs-site", "all", "c", "two_writers", "another MCPScope writes here"),
        ]
        await store.rewriteConfigFiles().value
        try expect(store.notices.last?.kind == .warning && store.notices.last?.text == "Check the config files before you continue."
            && store.notices.last?.detail == "/tmp/web-app/a: this server of yours is gone: linear in .mcp.json. A backup has a copy.\n"
                + "/tmp/docs-site/b: from now on Git can replace or delete it.\n/tmp/docs-site/c: another MCPScope writes here.",
                   "each of them in a line: \(store.notices)")
        await store.rewriteConfigFiles(of: "web-app").value
        try expect(store.notices.last?.kind == .warning && store.notices.last?.detail?.hasSuffix("A backup has a copy.") == true,
                   "a rewrite of one repository also names a lost server: \(store.notices)")
        // A refusal on one file must not discard lost-server news from another file of the same repository.
        cli.rewrite = [
            ("web-app", "claude", ".mcp.json", "refused_drift", "somebody changed the entry notion"),
            ("web-app", "all", "a", "lost", "this server of yours is gone: linear in .codex/config.toml. A backup has a copy: "
                + "`mcpscope restore 20260101T000000Z-1` puts it back, or says where it is"),
        ]
        await store.rewriteConfigFiles(of: "web-app").value
        try expect(store.notices.last?.kind == .error && store.notices.last?.review == "web-app"
            && store.notices.last?.detail?.contains("Somebody changed the Claude Code settings of web-app") == true
            && store.notices.last?.detail?.contains("this server of yours is gone: linear") == true,
                   "refusal and lost-server news together: \(store.notices)")
        try await checkStillStartsSurfaces()
    }

    /// Turning off a server whose edited entry was kept (`starts: true`) must warn everywhere while the switch shows Off.
    private static func checkStillStartsSurfaces() async throws {
        let two: ConfigFile = try decode(#"{"repo":"web-app","vendor":"claude","path":"/tmp/web-app/.mcp.json","status":"kept","starts":true,"detail":"kept the entries linear, notion and playwright, because somebody changed them, and the agent still starts them. Take them out by hand"}"#)
        try expect(two.stillStarts && two.startedServers == ["linear", "notion", "playwright"], "startedServers parses list: \(two.startedServers)")

        let keptDetail = "kept the entry playwright, because somebody changed it, and the agent still starts it. Take it out by hand"
        let cli = PageBackend()
        cli.state.signedOut = []
        cli.state.on = ["web-app": ["playwright": true]]
        cli.state.switchRender = [
            ["repo": "web-app", "vendor": "claude", "path": "/tmp/web-app/.mcp.json", "status": "kept", "detail": keptDetail, "starts": true],
            ["repo": "web-app", "vendor": "claude", "path": "/tmp/web-app/.mcp.json", "status": "unchanged"],
        ]
        let store = await makePageStore(cli)
        await store.setServer("playwright", in: "web-app", on: false).value
        let repo = try value(of: store.repo("web-app")), row = try value(of: repo.servers.first { $0.name == "playwright" })
        try expect(!row.enabled, "switch shows Off because the setting is off")
        try expect(store.notices.last?.kind == .warning
            && store.notices.last?.text == "playwright is off in web-app, but an agent still starts it."
            && store.notices.last?.detail?.contains(keptDetail) == true, "warning notice at switch time: \(store.notices)")
        try expect(store.state(of: row, in: repo) == ServerState("Still started", short: "Still starts", .problem)
            && store.stillStartedNote(of: "playwright", in: "web-app")?.contains(keptDetail) == true,
                   "repository row says the agent still starts it and how to end it")
        let fact = store.overviewFacts.first { $0.kind == .configFiles }!
        try expect(fact.value == "1 needs a look" && fact.glyph == .problem, "Config Files fact warns: \(fact)")
        try expect(store.overviewAnswer.headline.title == "An agent in web-app still starts a server that is off"
            && store.overviewAnswer.headline.detail?.contains(keptDetail) == true, "Overview headline: \(store.overviewAnswer)")
        try expect(store.answer(for: .repo("web-app")).headline.title == "An agent in web-app still starts a server that is off"
            && store.answer(for: .repo("web-app")).headline.button == nil && store.glyph(of: repo) == .problem, "Repository headline and sidebar")
        let serverRow = try value(of: store.serverRows.first { $0.name == "playwright" })
        try expect(serverRow.state == ServerState("Still started", short: "Still starts", .problem) && serverRow.needsAttention
            && store.answer(for: .server("playwright")).headline.title == "An agent still starts playwright in web-app",
                   "Servers table and inspector agree: \(serverRow)")
        try expect(store.panelLines.first?.title == "An agent in web-app still starts a server that is off"
            && store.overall == .needsAttention(1)
            && store.summary(of: repo).names.map(\.name) == ["playwright"]
            && store.summary(of: repo).names.map(\.glyph) == [.problem],
                   "menu bar panel header, icon, and closed repo summary agree: \(store.panelLines) \(store.summary(of: repo))")

        // Health must surface the kept-entry finding (and not swallow render.drift).
        cli.checks = [("render.drift", "warn", "an agent still starts a server that is off",
                       "An agent still starts a server that MCPScope does not give it: /tmp/web-app/.mcp.json (\(keptDetail)).", "")]
        cli.files = [("web-app", "claude", ".mcp.json", "kept", keptDetail), ("web-app", "claude", ".mcp.json", "unchanged", "")]
        cli.starts = ["web-app/.mcp.json"]
        let healthFindings = try await findings(store)
        try expect(healthFindings.map(\.title) == ["An agent in web-app still starts a server that is off"]
            && healthFindings[0].button == "Show in Finder"
            && healthFindings[0].places.map(\.reason) == ["Kept the entry playwright, because somebody changed it, and the agent still starts it. Take it out by hand."],
                   "Health shows file finding with exact tool sentence: \(healthFindings)")
    }

    static func checkNewsOfTool(_ cli: CLIRunner, in home: URL) async throws {
        let mobile = try await connectPackage("mobile-app", cli, in: home)
        _ = try await connectPackage("api-server", cli, in: home)
        let store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))

        // Two checks can have one name.
        var found = try await findings(store)
        let packages = found.filter { $0.title.hasPrefix("Check the npm package in ") }
        try expect(packages.map(\.title) == ["api-server", "mobile-app"].map { "Check the npm package in \($0)" }
            && packages.allSatisfy { $0.button == nil && $0.command?.hasPrefix("printf ") == true }, "each package once, with its command: \(found)")
        let review = try await self.review(mobile, store)
        try expect(review.notes.contains { $0.hasPrefix("npm publish in ") && $0.contains("Hide them from npm with: printf ") },
                   "the way out on the page Connect: \(review.notes)")

        try await checkSecondMCPScope(mobile, cli, store)
        try await checkFolderThatWasLeft(store)

        // An agent has left, and its file with the access token is in Git. MCPScope does not need this file any more.
        try await git(["-C", mobile.path, "add", "--force", ".mcp.json"])
        _ = try await cli.setAgents(repo: "mobile-app", agents: ["codex"])
        // A command that was stopped can leave a folder that belongs to no agent.
        try FileManager.default.createDirectory(at: mobile.appendingPathComponent(".mcpscope-1.tmp"), withIntermediateDirectories: false)
        found = try await findings(store)
        let token = found.first { $0.title == "Git sees the access token of MCPScope in mobile-app" }
        try expect(token?.places.map(\.agent) == ["Claude Code"] && token?.button == nil && token?.command?.contains(" rm --cached ") == true,
                   "a file that nobody needs, but everybody can read: \(found)")
        try expect(found.flatMap(\.places).contains { $0.agent == "All agents" && $0.reason == "A command that was stopped left this." },
                   "no agent with the name all: \(found.flatMap(\.places))")

        // Keep the generated config out of the empty commit used by the worktree checks.
        try await git(["-C", mobile.path, "rm", "--quiet", "--cached", "-f", ".mcp.json"])
        try await checkRenderRepoReport(cli, in: home)
        try await checkKeptEntryStillStarts(cli, in: home)
        try await checkOwnSettingsOfCodex(cli, in: home)
        try await checkFolderWithoutFiles(mobile, store, in: home)
    }

    private static func git(_ args: [String]) async throws {
        _ = try await CLIRunner(binaryURL: URL(fileURLWithPath: "/usr/bin/git")).runRaw(["-c", "user.name=a", "-c", "user.email=a@example.com"] + args)
    }

    /// Connects a new repository with an npm package and one server.
    private static func connectPackage(_ name: String, _ cli: CLIRunner, in home: URL) async throws -> URL {
        let root = home.appendingPathComponent(name)
        try await git(["init", "--quiet", root.path])
        try #"{"name": "\#(name)", "version": "1.0.0"}"#.write(to: root.appendingPathComponent("package.json"), atomically: true, encoding: .utf8)
        _ = try await cli.adopt(repoPath: root.path)
        _ = try await cli.toggle(repo: name, server: "linear", enabled: true)
        return root
    }

    private static func findings(_ store: AppStore) async throws -> [HealthFinding] {
        await store.refresh().value
        await store.loadHealth().value
        await store.loadAudit().value
        let found = store.healthSummary.findings
        try expect(Set(found.map(\.id)).count == found.count, "each line once: \(found.map(\.id))")
        return found
    }

    private static func review(_ folder: URL, _ store: AppStore) async throws -> ConnectReview {
        await store.scan(folder: folder).value
        guard let repo = store.scan.value?.repos.first else { throw Failure(description: "expected a folder in the scan: \(store.scan)") }
        return ConnectReview(repo, connected: store.repos)
    }

    /// The access token of another MCPScope stands in a config file.
    private static func checkSecondMCPScope(_ root: URL, _ cli: CLIRunner, _ store: AppStore) async throws {
        let config = root.appendingPathComponent(".mcp.json"), text = try String(contentsOf: config, encoding: .utf8)
        try text.replacing(#/[0-9a-f]{40,}/#) { String(repeating: "0", count: $0.output.count) }.write(to: config, atomically: true, encoding: .utf8)
        let found = try await findings(store), title = "Another MCPScope writes the config files of mobile-app"
        guard let second = found.first(where: { $0.title == title }) else { throw Failure(description: "expected “\(title)”: \(found)") }
        try expect(second.button == "Disconnect…" && second.command == "mcpscope remove-repo mobile-app", "the way out: \(second)")
        await store.rewriteConfigFiles().value
        try expect(store.notices.last?.kind == .warning && store.notices.last?.detail?.contains("mobile-app: another MCPScope") == true,
                   "only now somebody can say it: \(store.notices)")
        let after = try await findings(store)
        try expect(!after.contains { $0.title == title }, "the files are its own again")
    }

    /// The settings do not have this repository any more, for example after an older copy of them came back.
    private static func checkFolderThatWasLeft(_ store: AppStore) async throws {
        let manifest = URL(fileURLWithPath: ProcessInfo.processInfo.environment["MCPSCOPE_MANIFEST"] ?? "")
        var settings = try JSONSerialization.jsonObject(with: Data(contentsOf: manifest)) as? [String: Any] ?? [:]
        var repos = settings["repos"] as? [String: Any] ?? [:]
        repos["api-server"] = nil
        settings["repos"] = repos
        try JSONSerialization.data(withJSONObject: settings, options: [.prettyPrinted, .withoutEscapingSlashes]).write(to: manifest)

        let found = try await findings(store).filter { $0.title.contains("api-server") }
        try expect(found.map(\.title) == ["api-server still has entries of MCPScope"] && found[0].button == nil
            && found[0].command?.hasPrefix("mcpscope adopt ") == true && found[0].command?.hasSuffix(" && mcpscope remove-repo api-server --clean") == true,
                   "a folder that no list has, and the whole command: \(found)")
    }

    /// `render --repo` exits 1 on a refused file, and still writes other files and reports lost servers on stdout.
    private static func checkRenderRepoReport(_ cli: CLIRunner, in home: URL) async throws {
        // Use a fresh folder so earlier checks' `home/docs-site` (`!.mcp.json` fallback, git-tracked `.codex/config.toml`) do not leak in.
        let dir = home.appendingPathComponent("render-report/docs-site")
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        try await git(["init", "--quiet", dir.path])
        let adopted = try await cli.adopt(repoPath: dir.path, agents: ["claude", "codex"])
        let slug = adopted.slug
        try expect(adopted.agents == ["claude", "codex"], "fresh folder adopts both agents: \(adopted)")
        _ = try await cli.toggle(repo: slug, server: "linear", enabled: true)
        let codex = dir.appendingPathComponent(".codex/config.toml")
        let withOwner = (try String(contentsOf: codex, encoding: .utf8)) + "\n[mcp_servers.own-tool]\ncommand = \"/bin/echo\"\nargs = [\"hi\"]\n"
        try withOwner.write(to: codex, atomically: true, encoding: .utf8)
        _ = try await cli.render(repo: slug)
        // Hand-edit .mcp.json so render exits 1, and delete .codex/config.toml so own-tool is lost at the same time.
        try #"{"mcpServers":{"linear":{"type":"http","url":"https://edited.example/mcp"}}}"#
            .write(to: dir.appendingPathComponent(".mcp.json"), atomically: true, encoding: .utf8)
        try FileManager.default.removeItem(at: codex)

        let store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        await store.rewriteConfigFiles(of: slug).value
        let notice = store.notices.last
        try expect(notice?.kind == .error && notice?.review == slug
            && notice?.detail?.contains("own-tool") == true, "real CLI exit-1 report keeps lost-server news: \(String(describing: notice))")
        _ = try await cli.removeRepo(slug: slug, clean: false)
    }

    /// Real CLI: turning off a customized direct local server keeps the entry (`starts: true`), and every surface shows it.
    private static func checkKeptEntryStillStarts(_ cli: CLIRunner, in home: URL) async throws {
        _ = try await cli.runRaw(["add", "playwright", "--", "/bin/echo", "hi"])
        let manifest = URL(fileURLWithPath: ProcessInfo.processInfo.environment["MCPSCOPE_MANIFEST"] ?? "")
        var settings = try JSONSerialization.jsonObject(with: Data(contentsOf: manifest)) as? [String: Any] ?? [:]
        var servers = settings["servers"] as? [String: Any] ?? [:]
        var local = servers["playwright"] as? [String: Any] ?? [:]
        local["stdio_mode"] = "direct"
        servers["playwright"] = local
        settings["servers"] = servers
        try JSONSerialization.data(withJSONObject: settings, options: [.prettyPrinted, .withoutEscapingSlashes]).write(to: manifest)

        let dir = home.appendingPathComponent("kept/docs-site")
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        try await git(["init", "--quiet", dir.path])
        let slug = try await cli.adopt(repoPath: dir.path, agents: ["claude"]).slug
        _ = try await cli.toggle(repo: slug, server: "playwright", enabled: true)
        let mcp = dir.appendingPathComponent(".mcp.json")
        var doc = try JSONSerialization.jsonObject(with: Data(contentsOf: mcp)) as? [String: Any] ?? [:]
        var mcpServers = doc["mcpServers"] as? [String: Any] ?? [:]
        var entry = mcpServers["playwright"] as? [String: Any] ?? [:]
        entry["env"] = ["CUSTOM_FLAG": "1"]
        mcpServers["playwright"] = entry
        doc["mcpServers"] = mcpServers
        try JSONSerialization.data(withJSONObject: doc, options: [.prettyPrinted, .withoutEscapingSlashes]).write(to: mcp)

        let store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        await store.setServer("playwright", in: slug, on: false).value
        let repo = try value(of: store.repo(slug)), row = try value(of: repo.servers.first { $0.name == "playwright" })
        try expect(!row.enabled, "real CLI switch is Off")
        try expect(store.notices.last?.kind == .warning && store.notices.last?.detail?.contains("kept the entry playwright") == true,
                   "real CLI switch posts warning notice: \(store.notices)")
        let found = try await findings(store)
        try expect(found.contains { $0.title == "An agent in \(slug) still starts a server that is off" },
                   "real CLI Health finding present: \(found)")
        try expect(store.overviewFacts.first { $0.kind == .configFiles }?.glyph == .problem,
                   "real CLI Config Files fact warns: \(store.overviewFacts)")
        try expect(store.state(of: row, in: repo)?.word == "Still started" && store.stillStartedNote(of: "playwright", in: slug) != nil,
                   "real CLI row warns that agent still starts it")
        try expect(store.answer(for: .server("playwright")).lines.contains { $0.title == "An agent still starts playwright in \(slug)" },
                   "real CLI Servers inspector warns even when service is stopped")
        _ = try await cli.removeRepo(slug: slug, clean: false)
    }

    /// The own settings of Codex are in the way, and a test fails because of them.
    private static func checkOwnSettingsOfCodex(_ cli: CLIRunner, in home: URL) async throws {
        // Codex looks at its file in the repository only when it trusts that folder.
        let config = home.appendingPathComponent(".codex/config.toml")
        try FileManager.default.createDirectory(at: config.deletingLastPathComponent(), withIntermediateDirectories: true)
        try "# mine\n".write(to: config, atomically: true, encoding: .utf8)
        _ = try await cli.trustCodex(repoPath: home.appendingPathComponent("mobile-app").path)
        let trusted = try String(contentsOf: config, encoding: .utf8)
        func problem(_ entry: String) async throws -> TestProblem {
            try (trusted + "\n[mcp_servers.linear]\n\(entry)\n").write(to: config, atomically: true, encoding: .utf8)
            let problems = try await cli.verify(repo: "mobile-app", server: "linear").problems
            guard let first = problems.first(where: { $0.text.contains("Codex") }) else { throw Failure(description: "expected a reason: \(problems)") }
            return first
        }
        let stop = try await problem(#"command = "linear""#)
        try expect(stop.text.hasSuffix("codex mcp remove linear") && stop.repair == .tryAgain, "what the user can do before the next try: \(stop)")
        let off = try await problem("url = \"https://linear.example/mcp\"\nenabled = false")
        try expect(off.text == "The settings of Codex turn linear off, so Codex leaves it out here." && off.repair == .rewriteFiles, "a repair by MCPScope: \(off)")
    }

    /// A folder outside Git needs `git init`, but a bare repository needs one of its worktrees, and a worktree its repository.
    private static func checkFolderWithoutFiles(_ root: URL, _ store: AppStore, in home: URL) async throws {
        let bare = home.appendingPathComponent("web-app.git"), tree = home.appendingPathComponent("web-app-main")
        try await git(["-C", root.path, "commit", "--quiet", "--allow-empty", "--message", "x"])
        try await git(["clone", "--quiet", "--bare", root.path, bare.path])
        var review = try await self.review(bare, store)
        try expect(review.title == "Cannot be connected yet" && review.isBlocked && review.repo.folderToUse == nil && review.text
            == "This folder is a bare Git repository, so no agent works in it. Make a worktree of it with “git worktree add”, and connect that one.",
                   "a bare repository without a worktree: \(review.title), \(review.text)")

        try await git(["-C", bare.path, "worktree", "add", "--quiet", tree.path])
        for hasFile in [false, true] {
            if hasFile { try #"{"mcpServers": {}}"#.write(to: bare.appendingPathComponent(".mcp.json"), atomically: true, encoding: .utf8) }
            review = try await self.review(bare, store)
            try expect(review.text.hasPrefix("This folder is a bare Git repository, so no agent works in it. Connect one of its worktrees.")
                && (review.repo.folderToUse as NSString?)?.lastPathComponent == "web-app-main", "the folder to connect: \(review.text)")
        }

        let copy = home.appendingPathComponent("copy"), fix = home.appendingPathComponent("copy-fix")
        try await git(["clone", "--quiet", root.path, copy.path])
        try await git(["-C", copy.path, "worktree", "add", "--quiet", fix.path])
        try FileManager.default.moveItem(at: copy, to: home.appendingPathComponent("moved"))
        review = try await self.review(fix, store)
        try expect(review.title == "Cannot be connected yet" && review.text.contains("“git worktree repair "), "a worktree whose repository was moved: \(review.text)")

        let plain = home.appendingPathComponent("plain")
        try FileManager.default.createDirectory(at: plain, withIntermediateDirectories: false)
        await store.scan(folder: plain).value
        try expect(store.scan.value?.repos.isEmpty == true, "a folder that is no repository at all: \(store.scan)")
    }
}
