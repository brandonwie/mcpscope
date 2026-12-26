import MCPScopeCore
import SwiftUI

/// The checks in plain words: what is wrong first, each with its repair, then one line for everything that is fine.
struct HealthView: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        PageForm {
            Section {
                let summary = store.healthSummary, first = summary.findings.first { $0.rank < 2 }
                ForEach(summary.findings) { FindingRow(finding: $0, isFirstProblem: $0.id == first?.id) }
                if summary.isChecking {
                    HStack(spacing: Theme.gap) {
                        GlyphView(glyph: .working, size: 15).frame(width: Theme.gutter)
                        Text("Checking…")
                    }
                }
                if let title = summary.fineTitle { FineChecks(title: title, sentences: summary.fine, isAll: summary.findings.isEmpty) }
            }
            VersionsSection()
        }
        .navigationTitle(Route.Section.health.title)
        .toolbar {
            RewriteButton()
            ReloadButton(title: "Check Again", isLoading: store.health.isLoading || store.audit.isLoading)
        }
        .loadsResults {
            store.loadHealth()
            store.loadAudit()
            store.loadVersions()
        }
    }
}

private struct RewriteButton: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        let isBusy = store.isPending(.global(.configFiles))
        ProgressButton(title: "Rewrite Config Files", symbol: "square.and.pencil", isBusy: isBusy) { store.rewriteConfigFiles() }
            .labelStyle(.titleAndIcon)
            .help("Write the config files of all repositories and their worktrees again")
            .disabled(isBusy || store.repos.isEmpty)
    }
}

/// "12 checks are fine", which opens the list of them.
private struct FineChecks: View {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    let title: String
    let sentences: [String]
    /// Nothing is wrong, so this line is the answer of the page and has the symbol.
    let isAll: Bool
    @State private var isOpen = false

    var body: some View {
        let toggle = { withAnimation(reduceMotion ? nil : .easeOut(duration: 0.2)) { isOpen.toggle() } }
        DisclosureGroup(isExpanded: $isOpen) {
            VStack(alignment: .leading, spacing: 6) {
                ForEach(sentences, id: \.self) { Text($0) }
            }
            .foregroundStyle(.detail)
            .padding(.leading, textStart)
            .padding(.vertical, 4)
            .frame(maxWidth: .infinity, alignment: .leading)
        } label: {
            HStack(spacing: 0) {
                // The triangle takes the first 12 points.
                HStack { if isAll { GlyphView(glyph: .fine, size: 15) } }.frame(width: textStart - 12, alignment: .leading)
                Text(title)
                Spacer(minLength: 0)
            }
            .accessibilityElement(children: .combine)
            // The system opens the list only from the triangle, and on macOS 27 not at all for VoiceOver. The words look just as
            // much like a button.
            .contentShape(Rectangle())
            .onTapGesture(perform: toggle)
            .accessibilityAction(.default, toggle)
        }
    }

    /// The words start where those of the findings start. A symbol beside the triangle needs a little more room.
    private var textStart: CGFloat { Theme.gutter + Theme.gap + (isAll ? 6 : 0) }
}
