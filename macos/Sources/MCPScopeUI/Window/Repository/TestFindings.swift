import MCPScopeCore
import SwiftUI

/// Why a test failed, each reason with the button that helps, and what else the test has found.
struct TestFindings: View {
    @Environment(AppStore.self) private var store
    let problems: [TestProblem]
    let notes: [String]
    let repo: RepoRow
    /// The page has the buttons for these further up.
    var offered: Set<TestProblem.Repair> = []
    /// A row of a server has its symbol beside "Test failed" already.
    var hasGlyphs = false
    /// The buttons stand below their reasons, because beside them is no room.
    var isNarrow = false
    /// The problem whose button is the prominent one of the page.
    let first: TestProblem?

    var body: some View {
        let withButton = problems.withButton(besides: offered)
        let layout = isNarrow ? AnyLayout(VStackLayout(alignment: .leading, spacing: 4))
            : AnyLayout(HStackLayout(alignment: .firstTextBaseline, spacing: 12))
        VStack(alignment: .leading, spacing: 6) {
            ForEach(problems) { problem in
                layout {
                    HStack(alignment: .firstTextBaseline, spacing: 5) {
                        if hasGlyphs { GlyphView(glyph: .problem, size: 12).frame(width: 14) }
                        Text(problem.text).textSelection(.enabled).lineLimit(6).help(problem.text).detailText()
                    }
                    if withButton.contains(problem) {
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
}
