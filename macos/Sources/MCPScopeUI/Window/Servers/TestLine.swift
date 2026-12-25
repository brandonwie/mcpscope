import MCPScopeCore
import SwiftUI

/// The last test of a server in one repository.
struct TestLine: View {
    @Environment(AppStore.self) private var store
    let server: CatalogServerRow
    let repo: RepoRow

    var body: some View {
        if let result = store.testResult(of: server.name, in: repo.slug) {
            if let date = result.date {
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    GlyphView(glyph: result.success == nil ? .problem : .fine, size: 12).frame(width: 14)
                    VStack(alignment: .leading, spacing: 6) {
                        if let success = result.success { Text(success).textSelection(.enabled) }
                        findings(of: result)
                        HStack(spacing: 10) {
                            // The old result stays until the new one is there.
                            if result.isRunning { progress } else { Text(TestResult.when(date)).foregroundStyle(.detail) }
                            if !result.source.isEmpty { Button("Copy") { Clipboard.copy(result.source) }.buttonStyle(.link) }
                        }
                    }
                    .font(.detail)
                }
                .fixedSize(horizontal: false, vertical: true)
            } else {
                progress
            }
        }
    }

    @ViewBuilder
    private func findings(of result: TestResult) -> some View {
        if !(result.problems.isEmpty && result.notes.isEmpty) {
            let offered = store.repairsInFirstLines(about: server.name)
            // The headline is about this test, and the view has only one prominent button.
            let isHeadline = store.repoOfFirstLine(about: server) == repo.slug
            TestFindings(problems: result.problems, notes: result.notes, repo: repo, offered: offered, isNarrow: true,
                         first: isHeadline ? result.problems.withButton(besides: offered).first : nil)
        }
    }

    private var progress: some View {
        HStack(spacing: 6) {
            ProgressView().controlSize(.mini)
            Text("Testing…").font(.detail).foregroundStyle(.detail)
        }
    }
}
