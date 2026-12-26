import Foundation
import MCPScopeCore

extension AppStore {
    /// Changes the default on this computer. Each repository keeps its explicit choices.
    @discardableResult
    public func setDefault(_ server: String, on: Bool) -> Task<Void, Never> {
        setDefault(server, on: on, since: nil)
    }

    @discardableResult
    func setDefault(_ server: String, on: Bool, since seen: Seen?) -> Task<Void, Never> {
        let item = PendingItem.server(server)
        guard let previous = self.server(server)?.defaultEnabled else {
            post(.error, "Computer defaults are unavailable for \(server).", about: item)
            return Task {}
        }
        var after = self.seen(item)
        after.expectedDefault = on
        let undo = SwitchUndo(text: "\(server) is \(on ? "on" : "off") by default on this computer", item: item,
                              before: .computerDefault(server, wasOn: previous), seen: after)
        return changeDefault(undo, since: seen, failure: "Could not change the default for \(server)", edit: {
            let changed = $0.snapshot?.setDefault(server, on: on) ?? []
            for slug in changed { $0.newSessionSwitches.remove(ServerInRepo(server: server, repo: slug)) }
        }) { [self] in
            let result = try await backend.setDefault(server: server, enabled: on)
            // A default can rewrite files in several repositories at once.
            if let files = result.render?.files {
                for (slug, actions) in Dictionary(grouping: files, by: \.repo) {
                    toggleStarts[slug] = actions.filter(\.stillStarts)
                }
                recheckConfigFiles()
            }
            warn(undo.text, about: item, after: result)
        }
    }

    /// Drops the repository override. With the default off, the row disappears.
    @discardableResult
    public func inheritServer(_ server: String, in repo: String) -> Task<Void, Never> {
        inheritServer(server, in: repo, since: nil)
    }

    @discardableResult
    func inheritServer(_ server: String, in repo: String, since seen: Seen?) -> Task<Void, Never> {
        let item = PendingItem.serverInRepo(server: server, repo: repo)
        let row = self.repo(repo)?.servers.first { $0.name == server }
        var after = self.seen(item)
        after.expected = .init(enabled: nil, mode: nil)
        let undo = SwitchUndo(text: "\(repo) uses the computer default for \(server)", item: item,
                              before: .server(server, repo: repo, wasOn: previousOverride(row, for: server),
                                              exposure: row?.exposure.flatMap(Exposure.init)),
                              seen: after)
        let outcome = SwitchTiming(), key = ServerInRepo(server: server, repo: repo)
        return changeDefault(undo, since: seen, failure: "Could not use the default for \(server) in \(repo)", edit: {
            $0.snapshot?.inheritServer(server, in: repo)
            $0.newSessionSwitches.remove(key)
            if outcome.isForNewSessions { $0.newSessionSwitches.insert(key) }
        }) { [self] in
            let result = try await backend.inheritServer(repo: repo, server: server)
            let unchanged = (row?.enabled ?? false) == result.enabled && row?.isGateway != true
            outcome.isForNewSessions = recordSwitch(result, for: undo, isPin: unchanged)
        }
    }

    private func changeDefault(_ undo: SwitchUndo, since seen: Seen?, failure: String, edit: @escaping Edit,
                               work: @escaping @MainActor () async throws -> Void) -> Task<Void, Never> {
        remember(undo)
        return change(undo.item, failure: failure, edit: edit) { [self] in
            do {
                try await checkNothingElse(since: seen)
                try await work()
            } catch {
                forget(undo)
                throw error
            }
        }
    }
}

private extension StatusSnapshot {
    mutating func setDefault(_ name: String, on: Bool) -> [String] {
        guard let c = catalog.firstIndex(where: { $0.name == name }) else { return [] }
        catalog[c].defaultEnabled = on
        return applyDefault(catalog[c], in: nil)
    }

    mutating func inheritServer(_ name: String, in slug: String) {
        guard let server = catalog.first(where: { $0.name == name }) else { return }
        _ = applyDefault(server, in: slug)
    }

    /// Replay against the latest snapshot so a queued override survives a refresh.
    mutating func applyDefault(_ server: CatalogServerRow, in slug: String?) -> [String] {
        var users = Set(server.usedBy)
        var changed: [String] = []
        for r in repos.indices where slug == nil || repos[r].slug == slug {
            let previous = repos[r].servers.firstIndex(where: { $0.name == server.name })
            if let s = previous {
                if slug == nil && repos[r].servers[s].inherited != true { continue }
                repos[r].servers.remove(at: s)
                users.remove(repos[r].slug)
            }
            let grant = server.defaultEnabled == true && repos[r].canInherit(server)
            if (previous != nil) != grant { changed.append(repos[r].slug) }
            guard grant else { continue }
            var row = RepoServerRow(server, enabled: true, exposure: Exposure.native.rawValue)
            row.inherited = true
            let place = repos[r].servers.firstIndex { $0.name > server.name } ?? repos[r].servers.endIndex
            repos[r].servers.insert(row, at: place)
            users.insert(repos[r].slug)
        }
        if let c = catalog.firstIndex(where: { $0.name == server.name }) { catalog[c].usedBy = users.sorted() }
        return changed
    }
}
