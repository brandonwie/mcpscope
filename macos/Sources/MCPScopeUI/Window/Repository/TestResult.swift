import Foundation
import MCPScopeCore

/// What stands in the row of a server after a connection test.
public struct TestResult: Equatable, Sendable {
    /// Such as "14 tools, 212 ms". Nil when the test failed, and while the first one runs.
    public let success: String?
    /// Why the test failed. All reasons, because the first one is not always the cause.
    public let problems: [TestProblem]
    /// Good to know, although it changes nothing now.
    public let notes: [String]
    /// The next test runs. Until it ends, the row shows this result.
    public let isRunning: Bool
    public let date: Date?
}

/// A reason why a connection test failed, and what to do about it.
public struct TestProblem: Hashable, Identifiable, Sendable {
    public enum Repair: Sendable {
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

extension TestResult {
    /// Nil before the first test. `refused` are the files that MCPScope could not write again.
    init?(_ test: Loadable<VerifyReport>, refused: [ConfigFile]) {
        guard test.isLoading || test.value != nil || test.error != nil else { return nil }
        isRunning = test.isLoading
        date = test.loadedAt
        // After an error the value is from a test before it.
        let report = test.error == nil ? test.value : nil
        success = report?.success
        notes = report?.notes ?? []
        problems = (report?.problems ?? test.error.map { [TestProblem($0, .tryAgain)] } ?? []).map { problem in
            // The same click would only be refused again.
            problem.repair == .rewriteFiles && !refused.isEmpty ? .refused(refused) : problem
        }.unique
    }
}
