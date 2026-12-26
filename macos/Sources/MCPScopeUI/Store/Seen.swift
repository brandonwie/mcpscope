import Foundation
import MCPScopeCore

// A question or a form can be open for a long time, and another program can change in the meantime what it is about. So the
// store remembers what the user saw, looks again after the click, and sends nothing when something else is there by now. Then the
// question comes once more: the functions that ask take the sentence about the change as `after news`.

/// What a question, a form or an open sign-in is about, as the user saw it.
public struct Seen: Equatable, Sendable {
    public let item: PendingItem
    fileprivate var server: String?, repo: String?

    /// Where a remote server is, or what a local one runs.
    public fileprivate(set) var address: String?
    fileprivate var isCommand = false
    /// How MCPScope signs in to the server, as in `ServerFacts.authTier`.
    var account: String?
    /// The name that the user gave to the account. With another one, the service ends an open sign-in.
    fileprivate var accountName: String?
    fileprivate(set) var folder: String?
    /// The user has told Codex not to trust the folder.
    fileprivate var isRefusal: Bool?

    /// The result of a switch that Undo is allowed to change. A nil position
    /// means the row was removed. A nil mode leaves a later mode choice alone.
    struct Switch: Equatable, Sendable {
        let enabled: Bool?
        let mode: Exposure?
    }
    var expected: Switch?
    var expectedDefault: Bool?

    func switchChanged(in status: StatusSnapshot) -> Bool {
        if let expectedDefault { return status.catalog.first { $0.name == server }?.defaultEnabled != expectedDefault }
        guard let expected else { return false }
        let row = status.repos.first { $0.slug == repo }?.servers.first { $0.name == server }
        // An inherited row and no row both mean there is no repository override.
        if row?.inherited == true { return expected.enabled != nil }
        return row?.enabled != expected.enabled || (expected.mode != nil && (row?.exposure ?? "native") != expected.mode?.rawValue)
    }

    /// What is different by now, in one sentence. Something that is gone is no news: there the command line tool says it.
    fileprivate func news(in now: Seen) -> String? {
        let server = server ?? "", repo = repo ?? ""
        if let (old, new) = change(of: \.address, in: now) {
            if now.isCommand { return "\(server) got another command in the meantime, so nothing changed." }
            return "\(server) got another address in the meantime, \(new) in place of \(old), so nothing changed."
        }
        if let (_, new) = change(of: \.account, in: now) {
            switch new {
            case "vaulted_header": return "\(server) uses a key now, so nothing changed."
            case "broker": return "\(server) uses a sign-in now, so nothing changed."
            default: return "\(server) gets neither a key nor a sign-in from MCPScope now, so nothing changed."
            }
        }
        if let (old, new) = change(of: \.folder, in: now) {
            func short(_ path: String) -> String { (path as NSString).abbreviatingWithTildeInPath }
            return "\(repo) got another folder in the meantime, \(short(new)) in place of \(short(old)), so nothing changed."
        }
        if change(of: \.isRefusal, in: now) != nil {
            return "The settings of Codex changed while the question was open, so nothing changed here."
        }
        return nil
    }

    private func change<Fact: Equatable>(of fact: KeyPath<Seen, Fact?>, in now: Seen) -> (old: Fact, new: Fact)? {
        guard let old = self[keyPath: fact], let new = now[keyPath: fact], old != new else { return nil }
        return (old, new)
    }
}

extension AppStore {
    /// What this item is now. Take it when a question or a form opens, together with its words.
    /// - Parameter row: The row about Codex that the user has pressed.
    public func seen(_ item: PendingItem, _ row: AttentionItem? = nil) -> Seen {
        var seen = seen(item, in: snapshot)
        if let row { seen.isRefusal = row.isRefusal }
        return seen
    }

    /// Asks the command line tool what is different since then, and says it in one sentence. Do this in the work of a change,
    /// before the call that changes something. When there is news, the store has the new state already.
    func whatChanged(since seen: Seen) async throws -> String? {
        let fresh = try await backend.status()
        var now = self.seen(seen.item, in: fresh)
        if case let .codexTrust(slug) = seen.item, now.isRefusal == nil,
           let root = scan.value?.repos.first(where: { $0.connectedSlug == slug })?.root {
            // While no server is on there, only a look at the folder knows it.
            await checkAgain(root)
            now.isRefusal = self[found: root].flatMap(rowAboutCodex)?.isRefusal
        }
        let changed = seen.switchChanged(in: fresh) ? "The switch changed in the meantime. Nothing was undone." : nil
        guard let news = seen.news(in: now) ?? changed else { return nil }
        await reload().value
        return news
    }

    /// Ends an Undo when something else has the name by now, and says what is there.
    func checkNothingElse(since seen: Seen?) async throws {
        guard let seen, let news = try await whatChanged(since: seen) else { return }
        post(.warning, news, about: seen.item)
        throw CancellationError()
    }

    func seen(_ item: PendingItem, in status: StatusSnapshot?) -> Seen {
        var seen = Seen(item: item)
        switch item {
        case let .server(name): seen.server = name
        case let .serverInRepo(name, slug): (seen.server, seen.repo) = (name, slug)
        case let .repo(slug), let .codexTrust(slug): seen.repo = slug
        case let .backup(id):
            let backup = backups.value?.first { $0.id == id }
            (seen.server, seen.repo) = (backup?.server, backup?.repoSlug)
        case .global: break
        }
        if let server = status?.catalog.first(where: { $0.name == seen.server }) {
            let address = server.isRemote ? server.url : server.commandPreview
            seen.address = address?.isEmpty == false ? address : nil
            seen.isCommand = !server.isRemote
            // A question about a repository or a backup says nothing about the account.
            if case .server = item { (seen.account, seen.accountName) = (server.authTier, server.account) }
        }
        seen.folder = status?.repos.first { $0.slug == seen.repo }?.fullPath
        if case let .codexTrust(slug) = item { seen.isRefusal = status?.attention.first { $0.ignoredByCodex == slug }?.isRefusal }
        return seen
    }
}
