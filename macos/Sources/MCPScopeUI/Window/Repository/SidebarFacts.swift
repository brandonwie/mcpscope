import Foundation
import MCPScopeCore

extension AppStore {
    /// The repositories in the order in which people look for a name.
    public var reposByName: [RepoRow] {
        repos.sorted { $0.slug.localizedStandardCompare($1.slug) == .orderedAscending }
    }

    /// The symbol beside a repository. Nil while nothing in it needs the user. A pause is a choice of the
    /// user, and a stopped service has its own line, so neither of them marks every repository.
    public func glyph(of repo: RepoRow) -> StateGlyph? {
        let problems = attention.filter { item in
            item.severity != .info && (item.server ?? item.repo) != nil && concerns(item, .repo(repo.slug))
        }
        guard !problems.isEmpty else { return nil }
        return problems.contains { $0.severity == .critical } ? .critical : .problem
    }

    /// The symbol for all repositories together, while their list is closed.
    public var mostSevereGlyph: StateGlyph? {
        let glyphs = repos.compactMap(glyph)
        return glyphs.contains(.critical) ? .critical : glyphs.first
    }

    /// The line at the foot of the sidebar.
    public var serviceLine: (glyph: StateGlyph, text: String) {
        switch overall {
        case .starting: return (.working, isServiceStarting ? "Starting the service…" : "Reading the state…")
        case .stopped: return (.critical, "Service stopped")
        case .fine, .needsAttention:
            let isOutdated = attention.contains { $0.code == "service_outdated" }
            return isOutdated ? (.problem, "Service needs a restart") : (.fine, "Service running")
        }
    }
}
