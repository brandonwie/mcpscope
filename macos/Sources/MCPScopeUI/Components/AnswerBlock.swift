import MCPScopeCore
import SwiftUI

/// Shows an `Answer`: a headline with the one prominent button of the view, then a clear row for
/// everything else that needs the user or that the user has paused.
struct AnswerBlock: View {
    enum Style {
        /// Used inside grouped forms (Repository, Connect).
        case inline
        /// Elevated status banner card used at the top of Overview.
        case hero
    }

    @Environment(AppStore.self) private var store
    var scope: Answer.Scope = .everything
    /// For a page that knows more than the status.
    var answer: Answer?
    var style: Style = .inline

    var body: some View {
        let answer = self.answer ?? store.answer(for: scope)
        let followUps = Array(answer.lines.dropFirst())
        let stack = VStack(alignment: .leading, spacing: style == .hero ? 14 : 12) {
            headline(answer.headline)
            if !followUps.isEmpty {
                Divider()
                VStack(alignment: .leading, spacing: 6) {
                    ForEach(followUps) { line in
                        FollowUpRow(line: line, gutter: gutter) {
                            CopyCommandButton(line.commandToCopy).buttonStyle(.bordered)
                            if let title = line.button { button(title, line).buttonStyle(.bordered) }
                        }
                    }
                }
            }
        }
        if style == .hero {
            let heroTint: StateGlyph? = answer.headline.showsGlyph ? answer.headline.glyph : nil
            stack
                .padding(20)
                .frame(maxWidth: .infinity, alignment: .leading)
                .cardContainer(radius: 14, tint: heroTint)
        } else {
            stack
        }
    }

    /// All lines start at the same edge.
    private var gutter: CGFloat { style == .hero ? 44 : 36 }

    private func headline(_ line: Answer.Line) -> some View {
        HStack(alignment: .center, spacing: 14) {
            if line.showsGlyph {
                GlyphBadge(
                    glyph: line.glyph,
                    boxSize: gutter,
                    glyphSize: style == .hero ? 22 : 19
                )
            } else if style == .hero {
                BrandMark(size: 40).frame(width: gutter, height: gutter)
            }
            AnswerLineLink(line: line) {
                VStack(alignment: .leading, spacing: 4) {
                    Text(line.title)
                        .font(style == .hero ? .heroHeadline : .pageHeadline)
                        .foregroundStyle(.primary)
                        .accessibilityAddTraits(.isHeader)
                    if let detail = line.detail {
                        Text(detail)
                            .font(.callout)
                            .foregroundStyle(.detail)
                    }
                }
                .lineLimit(line.commandToCopy != nil ? nil : 6)
                .fixedSize(horizontal: false, vertical: true)
            }
            Spacer(minLength: 12)
            HStack(spacing: 8) {
                CopyCommandButton(line.commandToCopy)
                    .buttonStyle(.bordered)
                    .controlSize(style == .hero ? .large : .regular)
                if let title = line.button {
                    button(title, line)
                        .buttonStyle(.borderedProminent)
                        .controlSize(style == .hero ? .large : .regular)
                }
            }
        }
        // The same height with and without a problem, so that the list below does not jump.
        .frame(minHeight: style == .hero ? 48 : 44)
    }

    private func button(_ title: String, _ line: Answer.Line) -> some View {
        Button(title) { store.repair(line) }.disabled(store.isRepairing(line))
    }
}

private struct FollowUpRow<Actions: View>: View {
    @Environment(AppStore.self) private var store
    @Environment(\.colorSchemeContrast) private var contrast
    let line: Answer.Line
    let gutter: CGFloat
    @ViewBuilder let actions: Actions
    @State private var isHovered = false

    private var isInteractive: Bool {
        line.problem.flatMap(store.place) != nil
    }

    var body: some View {
        HStack(spacing: 12) {
            GlyphView(glyph: line.glyph, size: 15)
                .frame(width: gutter)
            AnswerLineLink(line: line) {
                HStack(spacing: 6) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(line.title)
                            .font(.system(size: 13.5, weight: .medium))
                            .foregroundStyle(.primary)
                        // A pause needs no reason, because the user chose it.
                        if line.glyph != .paused, let detail = line.detail {
                            Text(detail)
                                .font(.detail)
                                .foregroundStyle(.detail)
                                .lineLimit(line.commandToCopy != nil ? nil : 2)
                                .fixedSize(horizontal: false, vertical: true)
                        }
                    }
                    if isInteractive {
                        Image(systemName: "chevron.right")
                            .font(.system(size: 10, weight: .semibold))
                            .foregroundStyle(.detail)
                            .opacity(isHovered || contrast == .increased ? 0.9 : 0.45)
                            .accessibilityHidden(true)
                    }
                }
            }
            .help(line.detail ?? "")
            Spacer(minLength: Theme.gap)
            HStack(spacing: 8) { actions }
        }
        .padding(.vertical, 6)
        .padding(.horizontal, 6)
        .frame(minHeight: 38)
        .background {
            if isInteractive && isHovered {
                RoundedRectangle(cornerRadius: Theme.controlRadius, style: .continuous)
                    .fill(.cardHoverFill)
                    .strokeBorder(contrast == .increased ? Theme.brand : Color.clear, lineWidth: 1)
            }
        }
        .onHover { isHovered = $0 }
    }
}

/// Text that opens the thing it is about. A line about nothing in particular is plain text.
private struct AnswerLineLink<Label: View>: View {
    @Environment(AppStore.self) private var store
    let line: Answer.Line
    @ViewBuilder let label: Label

    var body: some View {
        if let problem = line.problem, let place = store.place(of: problem) {
            Button { store.show(place) } label: {
                label.frame(maxWidth: .infinity, alignment: .leading).contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .contextMenu { CopyCommandButton(problem.command) }
        } else {
            label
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
