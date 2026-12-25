import MCPScopeCore

/// What the tests of several servers in a repository have found alike, such as config files that do not point to
/// MCPScope. It stands once above the servers, and not in every row.
public struct SharedFindings: Equatable, Sendable {
    public let problems: [TestProblem]
    public let notes: [String]
    public var isEmpty: Bool { problems.isEmpty && notes.isEmpty }

    init(_ results: [TestResult]) {
        func shared<Finding: Hashable>(_ findings: [Finding]) -> [Finding] {
            let count = Dictionary(findings.map { ($0, 1) }, uniquingKeysWith: +)
            return findings.unique.filter { count[$0]! > 1 }
        }
        problems = shared(results.flatMap(\.problems))
        notes = shared(results.flatMap(\.notes))
    }
}

extension TestResult {
    /// What is left for the row of the server.
    public func without(_ shared: SharedFindings) -> TestResult {
        TestResult(success: success, problems: problems.filter { !shared.problems.contains($0) },
                   notes: notes.filter { !shared.notes.contains($0) }, isRunning: isRunning, date: date)
    }
}

extension AppStore {
    public func sharedFindings(in repo: RepoRow) -> SharedFindings {
        SharedFindings(repo.servers.compactMap { testResult(of: $0.name, in: repo.slug) })
    }
}
