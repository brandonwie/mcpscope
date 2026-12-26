import Foundation
import MCPScopeCore

extension AppStore {
    /// The repositories in the order in which people look for a name.
    public var reposByName: [RepoRow] {
        repos.sorted { $0.slug.localizedStandardCompare($1.slug) == .orderedAscending }
    }

    /// Count the switches, even when a server needs a sign-in or is paused everywhere.
    package func enabledCount(in repo: RepoRow) -> Int {
        repo.servers.filter { $0.enabled && hasSwitch($0, in: repo) }.count
    }

    /// The symbol beside a repository. Nil while nothing in it needs the user. A pause is a choice of the
    /// user, and a stopped service has its own line, so neither of them marks every repository.
    public func glyph(of repo: RepoRow) -> StateGlyph? {
        let place = Answer.Scope.repo(repo.slug)
        let problems = attention.filter { $0.severity != .info && ($0.server ?? $0.repo) != nil && concerns($0, place) }
        if problems.contains(where: { $0.severity == .critical }) { return .critical }
        // The page of the repository says why.
        return problems.isEmpty && findings(in: place, besides: problems).isEmpty ? nil : .problem
    }

    /// The symbol for all repositories together, while their list is closed.
    public var mostSevereGlyph: StateGlyph? {
        let glyphs = repos.compactMap(glyph)
        return glyphs.contains(.critical) ? .critical : glyphs.first
    }

    /// The line at the foot of the sidebar. It opens Health, and `help` can say more.
    public var serviceLine: (glyph: StateGlyph, text: String, help: String) {
        let state = serviceState
        return (state.glyph, state.label, (state == .unknown ? loadError : nil) ?? "Show Health")
    }

    /// How many things need the user. A state that nobody can read is one of them.
    public var problemCount: Int {
        attention.filter { $0.severity != .info }.count + stillStartedProblems().count + (loadError == nil ? 0 : 1)
    }
}
