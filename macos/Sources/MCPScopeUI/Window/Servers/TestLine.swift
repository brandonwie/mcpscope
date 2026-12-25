import MCPScopeCore
import SwiftUI

/// The last test of a server in one repository. After a failed one each reason has the button that helps.
struct TestLine: View {
    @Environment(AppStore.self) private var store
    let server: CatalogServerRow
    let repo: RepoRow

    var body: some View {
        let isTesting = store.connectionTest(of: server.name, in: repo.slug).isLoading
        if let summary = store.testSummary(of: server, in: repo) {
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                GlyphView(glyph: summary.works ? .fine : .problem, size: 12).frame(width: 14)
                VStack(alignment: .leading, spacing: 4) {
                    if let success = summary.success { Text(success).textSelection(.enabled) }
                    reasons(of: summary)
                    HStack(spacing: 10) {
                        // The old result stays until the new one is there.
                        if isTesting {
                            progress
                        } else if let time = summary.time {
                            Text("Last test: \(RequestRow.time(time, seconds: false))").foregroundStyle(.detail)
                        }
                        if !summary.works { Button("Copy") { Clipboard.copy(summary.source) }.buttonStyle(.link) }
                    }
                }
                .font(.detail)
            }
            .fixedSize(horizontal: false, vertical: true)
        } else if isTesting {
            progress
        }
    }

    private func reasons(of summary: TestSummary) -> some View {
        let reasons = store.reasons(of: summary, for: server)
        let first = store.repoOfFirstLine(about: server) == repo.slug ? reasons.compactMap(\.button).first : nil
        return ForEach(reasons, id: \.reason.id) { reason, remedy in
            Text(reason.text).lineLimit(6).textSelection(.enabled).help(reason.text)
            if let remedy {
                let button = Button(remedy.title) { store.apply(remedy, to: server.name, in: repo.slug) }
                    .controlSize(.small)
                    .disabled(store.isApplying(remedy, to: server.name, in: repo.slug))
                // The headline is about this test, and the view has only one prominent button.
                Group { if remedy == first { button.buttonStyle(.borderedProminent) } else { button } }
                    .padding(.bottom, 4)
            }
        }
    }

    private var progress: some View {
        HStack(spacing: 6) {
            ProgressView().controlSize(.mini)
            Text("Testing…").font(.detail).foregroundStyle(.detail)
        }
    }
}
