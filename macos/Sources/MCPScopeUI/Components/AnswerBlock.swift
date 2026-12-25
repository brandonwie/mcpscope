import MCPScopeCore
import SwiftUI

/// Shows an `Answer`: a headline with the one prominent button of the view, then a quiet line for
/// everything else that needs the user or that the user has paused.
struct AnswerBlock: View {
    enum Style { case panel, page }

    @Environment(AppStore.self) private var store
    var scope: Answer.Scope = .everything
    var style: Style = .page
    /// For a page that knows more than the status.
    var answer: Answer?

    var body: some View {
        let answer = self.answer ?? store.answer(for: scope)
        VStack(alignment: .leading, spacing: style == .panel ? 8 : 12) {
            headline(answer.headline)
            ForEach(answer.lines.dropFirst()) { line in
                HStack(spacing: Theme.gap) {
                    GlyphView(glyph: line.glyph, size: 14).frame(width: gutter)
                    link(to: line) {
                        VStack(alignment: .leading, spacing: 1) {
                            Text(line.title).font(style == .panel ? .system(size: 13) : .body)
                            // A page has room for the reason. A pause needs none, because the user chose it.
                            if style == .page, line.glyph != .paused, let detail = line.detail {
                                Text(detail).font(.detail).foregroundStyle(.detail).lineLimit(2)
                            }
                        }
                    }
                    .help(line.detail ?? "")
                    Spacer(minLength: Theme.gap)
                    if let title = line.button { button(title, line) }
                }
            }
        }
    }

    /// All lines start at the same edge.
    private var gutter: CGFloat { style == .panel ? Theme.gutter : 32 }

    private func headline(_ line: Answer.Line) -> some View {
        HStack(spacing: Theme.gap) {
            GlyphView(glyph: line.glyph, size: style == .panel ? 20 : 26).frame(width: gutter)
            link(to: line) {
                VStack(alignment: .leading, spacing: 2) {
                    Text(line.title)
                        .font(style == .panel ? .panelHeadline : .pageHeadline)
                        .accessibilityAddTraits(.isHeader)
                    if let detail = line.detail {
                        Text(detail).font(style == .panel ? .detail : .callout).foregroundStyle(.detail)
                    }
                }
                .lineLimit(style == .panel ? 2 : 6)
                .fixedSize(horizontal: false, vertical: true)
            }
            Spacer(minLength: Theme.gap)
            if let title = line.button { button(title, line).buttonStyle(.borderedProminent) }
        }
        // The same height with and without a problem, so that the list below does not jump.
        .frame(minHeight: style == .panel ? 38 : 44)
    }

    private func button(_ title: String, _ line: Answer.Line) -> some View {
        // Without an item of the status the only thing to do is to read the state again.
        Button(title) { if let problem = line.problem { store.fix(problem) } else { store.refresh() } }
            .disabled(line.glyph != .working && line.problem.map(store.isFixing) == true)
    }

    /// Text that opens the thing it is about. A line about nothing in particular is plain text.
    @ViewBuilder
    private func link(to line: Answer.Line, @ViewBuilder _ label: () -> some View) -> some View {
        if let problem = line.problem, let place = store.place(of: problem) {
            Button { store.show(place) } label: { label().contentShape(Rectangle()) }
                .buttonStyle(.plain)
                .contextMenu { CopyCommandButton(problem.command) }
        } else {
            label()
        }
    }
}

extension AppStore {
    /// Where the window shows more about this item. Nil when the user is there already.
    func place(of item: AttentionItem) -> Route? {
        let place: Route
        if let server = item.server {
            place = .servers(server)
        } else if let repo = item.repo {
            place = .repos(repo)
        } else {
            place = .health
        }
        return visible.contains(.window) && !visible.contains(.panel) && place == route ? nil : place
    }
}
