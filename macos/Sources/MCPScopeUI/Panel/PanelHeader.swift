import MCPScopeCore
import SwiftUI

/// The first lines of the panel: "Everything works", or the first problem with the one prominent button that
/// repairs it. Then a line for each further problem and for each pause.
struct PanelHeader: View {
    @Environment(AppStore.self) private var store
    @Environment(PanelModel.self) private var panel

    var body: some View {
        let lines = panel.lines
        VStack(alignment: .leading, spacing: 8) {
            if let first = lines.first {
                KeepsRoom(held: first) { line in
                    if line.id == PanelLine.everythingWorks && line.button == nil {
                        HStack(spacing: Theme.gap) {
                            Glyph(line: line, size: 14)
                            Text("MCPScope").font(.panelHeadline).accessibilityValue(line.title)
                            Spacer(minLength: 0)
                            Button("Mac Defaults") { store.leavePanel(for: .overview) }
                                .buttonStyle(.borderless).font(.detail)
                                .help("Choose defaults for repositories on this Mac")
                            MoreMenu().hidden()
                        }
                        .frame(height: Headline.titleHeight)
                        .help([line.title, line.detail].compactMap { $0 }.joined(separator: ". "))
                        .accessibilityElement(children: .contain)
                    } else {
                        Headline(line: line)
                    }
                }
                .accessibilitySortPriority(1)
                .overlay(alignment: .topTrailing) {
                    HStack(spacing: 6) {
                        LineButton(line: first.line).buttonStyle(.borderedProminent)
                        MoreMenu()
                    }
                    .frame(height: Headline.titleHeight)
                }
            }
            ForEach(panel.furtherLines) { held in
                KeepsRoom(held: held) { FurtherLine(line: $0) }
            }
            if panel.hiddenLines > 0 { MoreProblems(count: panel.hiddenLines) }
            // An action that failed at a place that the user does not see any more.
            ForEach(panel.otherFailures) { FailureText(notice: $0, text: $0.sentence) }
        }
        .padding(.horizontal, Theme.panelEdge)
        .onChange(of: lines, initial: true) { _, lines in panel.remember(lines) }
    }
}

/// A solved line takes as much room as the problem before, so nothing below it moves.
private struct KeepsRoom<Content: View>: View {
    let held: HeldLine
    @ViewBuilder let content: (PanelLine) -> Content

    var body: some View {
        ZStack(alignment: .topLeading) {
            if let before = held.solvedFrom { content(before).hidden() }
            content(held.line)
        }
    }
}

private struct Headline: View {
    /// The title and the buttons beside it.
    static let titleHeight: CGFloat = 24
    /// Above and below the title. So its first line stands beside the buttons, no matter how many follow.
    private static let titleEdge: CGFloat = 3
    /// Two lines in every state, so that the list below does not jump.
    private static let height: CGFloat = 40

    @Environment(AppStore.self) private var store
    @Environment(PanelModel.self) private var panel
    let line: PanelLine

    var body: some View {
        HStack(alignment: .top, spacing: Theme.gap) {
            Glyph(line: line, size: 20).frame(height: Self.height)
            PlaceLink(line: line) {
                VStack(alignment: .leading, spacing: 0) {
                    HStack(spacing: 0) {
                        // A long name takes two lines beside the button, and what is wrong comes after it.
                        Text(line.title)
                            .font(.panelHeadline)
                            .lineLimit(4)
                            .fixedSize(horizontal: false, vertical: true)
                            .padding(.vertical, Self.titleEdge)
                            .accessibilityAddTraits(.isHeader)
                        Spacer(minLength: Theme.gap)
                        // The buttons lie over the text, because a button cannot stand in a button. This keeps their room.
                        HStack(spacing: 6) {
                            LineButton(line: line).buttonStyle(.borderedProminent)
                            MoreMenu()
                        }
                        .hidden()
                    }
                    .frame(minHeight: Self.titleHeight)
                    detail.font(.detail).foregroundStyle(.detail)
                }
                .frame(minHeight: Self.height)
            }
        }
    }

    @ViewBuilder
    private var detail: some View {
        if let failure = store.failure(of: line) {
            Text(failure.sentence).lineLimit(3).fixedSize(horizontal: false, vertical: true)
        } else if let detail = line.detail {
            ViewThatFits(in: .horizontal) {
                if let addition = line.addition { Text(detail + " " + addition).lineLimit(1) }
                // Without a list there is room for a long reason, and nothing else would say it.
                Text(detail).lineLimit(panel.content == .nothing ? 8 : 3).fixedSize(horizontal: false, vertical: true)
            }
        }
    }
}

/// A further problem or a pause. It has one line, and the reason below it only when its button did not help.
private struct FurtherLine: View {
    @Environment(AppStore.self) private var store
    let line: PanelLine

    var body: some View {
        VStack(alignment: .leading, spacing: 1) {
            HStack(spacing: 0) {
                Glyph(line: line, size: 14).padding(.trailing, Theme.gap)
                PlaceLink(line: line) {
                    Text(line.title).font(.system(size: 13)).lineLimit(3).fixedSize(horizontal: false, vertical: true)
                }
                Spacer(minLength: Theme.gap)
                LineButton(line: line).buttonStyle(.bordered)
            }
            .frame(minHeight: 24)
            // A pause may leave a direct command running in some repositories.
            if line.problem?.isPause == true, line.problem?.repos != nil, let detail = line.detail {
                Text(detail).font(.detail).foregroundStyle(.detail).fixedSize(horizontal: false, vertical: true)
                    .padding(.leading, Theme.gutter + Theme.gap)
            }
            if let failure = store.failure(of: line) {
                PlaceLink(line: line) {
                    Text(failure.detail ?? failure.text)
                        .font(.detail)
                        .foregroundStyle(.detail)
                        .lineLimit(2)
                        .fixedSize(horizontal: false, vertical: true)
                }
                .padding(.leading, Theme.gutter + Theme.gap)
            }
        }
    }
}

/// The symbol of a line. The words beside it say the same, so VoiceOver skips it.
private struct Glyph: View {
    let line: PanelLine
    let size: CGFloat

    var body: some View {
        ZStack {
            if let glyph = line.glyph { GlyphView(glyph: glyph, size: size) }
        }
        .frame(width: Theme.gutter)
        .accessibilityHidden(true)
    }
}

/// The button that repairs what the line says.
private struct LineButton: View {
    @Environment(AppStore.self) private var store
    let line: PanelLine

    var body: some View {
        if let title = line.button {
            Button(title) { store.fixFromPanel(line) }
                .accessibilityLabel("\(title), \(line.fullTitle)")
                .disabled(!store.canFix(line))
                .fixedSize()
        }
    }
}

/// Text that opens the window at the server or the repository that it is about.
private struct PlaceLink<Content: View>: View {
    @Environment(AppStore.self) private var store
    let line: PanelLine
    @ViewBuilder let content: Content

    var body: some View {
        let words = [line.fullTitle, store.failure(of: line)?.sentence ?? line.fullDetail].compactMap { $0 }.joined(separator: "\n")
        if let problem = line.problem, let place = store.place(of: problem) {
            Button { store.leavePanel(for: place) } label: { content.contentShape(Rectangle()) }
                .buttonStyle(.plain)
                .help(words)
                .contextMenu { CopyCommandButton(problem.command) }
        } else {
            // A long reason is cut, and no click on the text leads to the rest of it.
            content.accessibilityElement(children: .combine).help(line.button == nil ? "" : words)
        }
    }
}

/// When a lot is wrong at once, the header must not take the place of the list.
private struct MoreProblems: View {
    @Environment(AppStore.self) private var store
    let count: Int

    var body: some View {
        HStack {
            Text("\(count) more").font(.system(size: 13))
            Spacer()
            Button("Show All") { store.leavePanel(for: .overview) }
        }
        .padding(.leading, Theme.gutter + Theme.gap)
        .frame(minHeight: 24)
    }
}
