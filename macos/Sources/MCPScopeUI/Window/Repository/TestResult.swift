import Foundation
import MCPScopeCore

/// What a connection test has found, in words for people. The pages of a repository and of a server show the same.
public struct TestResult: Equatable, Sendable {
    /// Such as "14 tools, 212 ms". Nil when the test failed, and while the first one runs.
    public let success: String?
    /// Why the test failed. All reasons, because the first one is not always the cause.
    public private(set) var problems: [TestProblem]
    /// Good to know, although it changes nothing now.
    public private(set) var notes: [String]
    /// The words of the test itself, for somebody who looks for the cause. Empty when nothing failed.
    public let source: String
    /// The next test runs. Until it ends, the page shows this result.
    public let isRunning: Bool
    /// When the test ended. Nil while the first one runs.
    public let date: Date?
}

/// A reason why a connection test failed, and what to do about it.
public struct TestProblem: Hashable, Identifiable, Sendable {
    public enum Repair: CaseIterable, Sendable {
        case rewriteFiles, startService, restartService, resume, signIn, enterKey, review, tryAgain

        public var title: String {
            switch self {
            case .rewriteFiles: return "Rewrite Config Files"
            case .startService: return "Start"
            case .restartService: return "Restart Service"
            case .resume: return "Resume"
            case .signIn: return "Sign In"
            case .enterKey: return "Enter Key…"
            case .review: return "Review…"
            case .tryAgain: return "Try Again"
            }
        }

        /// The same repair in the list of problems. Nil when only a test asks for it.
        var action: AttentionItem.Action? {
            switch self {
            case .startService: return .startService
            case .restartService: return .restartService
            case .resume: return .resume
            case .signIn: return .signIn
            case .enterKey: return .setHeader
            case .rewriteFiles, .review, .tryAgain: return nil
            }
        }
    }

    public var id: String { text }
    public let text: String
    public let repair: Repair

    init(_ text: String, _ repair: Repair) {
        self.text = text
        self.repair = repair
    }

    /// MCPScope may not write these files, so the user has to look at them.
    static func refused(_ files: [ConfigFile]) -> TestProblem { TestProblem(files.whyRefused, .review) }
}

extension [TestProblem] {
    /// The problems that have a button. One is enough when it repairs two of them, and the page can have it further up.
    package func withButton(besides offered: Set<TestProblem.Repair>) -> [TestProblem] {
        filter { problem in !offered.contains(problem.repair) && first { $0.repair == problem.repair } == problem }
    }
}

extension TestResult {
    /// Nil before the first test. `refused` are the files that MCPScope could not write again.
    init?(_ test: Loadable<VerifyReport>, refused: @autoclosure () -> [ConfigFile]) {
        guard test.isLoading || test.value != nil || test.error != nil else { return nil }
        isRunning = test.isLoading
        date = test.loadedAt
        // After an error the value is from a test before it.
        let report = test.error == nil ? test.value : nil
        success = report?.success
        notes = report?.notes ?? []
        source = test.error ?? report?.failures.joined(separator: "\n") ?? ""
        let found: [TestProblem] = report?.problems ?? test.error.map { [TestProblem($0, .tryAgain)] } ?? []
        // A click on Rewrite would only be refused.
        let refused = found.contains { $0.repair == .rewriteFiles } ? refused() : []
        problems = found.map { $0.repair == .rewriteFiles && !refused.isEmpty ? .refused(refused) : $0 }.unique
    }

    /// What is left for the row of the server.
    public func without(_ shared: SharedFindings) -> TestResult {
        var rest = self
        rest.problems.removeAll(where: shared.problems.contains)
        rest.notes.removeAll(where: shared.notes.contains)
        return rest
    }

    /// When the test was, such as "Tested at 10:31".
    static func when(_ date: Date, now: Date = Date()) -> String {
        Calendar.current.isDate(date, inSameDayAs: now)
            ? "Tested at \(date.formatted(date: .omitted, time: .shortened))"
            : "Tested on \(date.formatted(date: .abbreviated, time: .shortened))"
    }
}
