import MCPScopeCore
import SwiftUI

/// Why a test failed, each reason with the button that helps, and what else the test has found.
struct TestFindings: View {
    @Environment(AppStore.self) private var store
    let problems: [TestProblem]
    let notes: [String]
    let repo: RepoRow
    /// The same servers have these problems too, and they stand further up.
    var above: [TestProblem] = []
    /// A row of a server has its symbol beside "Test failed" already.
    var hasGlyphs = false
    /// The problem whose button is the prominent one of the page.
    let first: TestProblem?

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            ForEach(problems) { problem in
                HStack(alignment: .firstTextBaseline, spacing: 12) {
                    HStack(alignment: .firstTextBaseline, spacing: 5) {
                        if hasGlyphs { GlyphView(glyph: .problem, size: 12).frame(width: 14) }
                        Text(problem.text).textSelection(.enabled).detailText()
                    }
                    if hasButton(problem) {
                        if problem == first { button(problem).buttonStyle(.borderedProminent) } else { button(problem) }
                    }
                }
            }
            ForEach(notes, id: \.self) { Text($0).textSelection(.enabled).detailText() }
        }
    }

    private func button(_ problem: TestProblem) -> some View {
        Button(problem.repair.title) { store.repair(problem, in: repo.slug) }
            .controlSize(.small)
            .disabled(store.isRepairing(problem, in: repo.slug))
    }

    /// One button is enough when it repairs two problems.
    private func hasButton(_ problem: TestProblem) -> Bool {
        (above + problems).first { $0.repair == problem.repair } == problem
    }
}
