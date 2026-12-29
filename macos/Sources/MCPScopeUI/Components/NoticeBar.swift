import SwiftUI

extension View {
    /// Says at the bottom of the window what a change has done, and offers to take it back.
    func showsNotices(of store: AppStore) -> some View {
        safeAreaInset(edge: .bottom, spacing: 0) { NoticeBar(store: store) }
    }
}

/// An error stays until the user closes it. Other notices expire.
private struct NoticeBar: View {
    let store: AppStore
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast

    var body: some View {
        VStack(spacing: 0) {
            // An error is never replaced by a success.
            if let notice = store.notices.last(where: { $0.kind == .error }) ?? newestNotice {
                bar(glyph: notice.kind.glyph, accent: accentColor(for: notice.kind), text: notice.text, detail: notice.detail) {
                    if notice.kind == .error || notice.namesRepair || notice.detail?.contains("\n") == true {
                        Button {
                            Clipboard.copy([notice.text, notice.detail].compactMap { $0 }.joined(separator: "\n"))
                        } label: {
                            Label("Copy", systemImage: "doc.on.doc")
                        }
                        .buttonStyle(.bordered)
                    }
                    if let id = notice.backupID {
                        Button {
                            store.askToUndo(notice)
                        } label: {
                            Label("Undo…", systemImage: "arrow.uturn.backward")
                        }
                        .buttonStyle(.bordered)
                        .disabled(store.isPending(.backup(id)))
                    }
                    if let repo = notice.review.flatMap(store.repo) {
                        Button {
                            store.dismiss(notice)
                            store.review(repo)
                        } label: {
                            Label("Review…", systemImage: "eye")
                        }
                        .buttonStyle(.borderedProminent)
                    }
                } close: { store.dismiss(notice) }
                .id(notice.id)
            } else if let undo = visibleSwitch {
                bar(glyph: .fine, accent: Theme.brand, text: undo.text + ".", detail: nil) {
                    Button {
                        store.undoLastSwitch()
                    } label: {
                        Label("Undo", systemImage: "arrow.uturn.backward")
                    }
                    .buttonStyle(.bordered)
                } close: { store.seenSwitch = undo.id }
                .id(undo.id)
                .task(id: undo.id) {
                    try? await Task.sleep(for: store.timing.info)
                    if !Task.isCancelled { store.seenSwitch = undo.id }
                }
            }
        }
        .animation(reduceMotion ? nil : .easeOut(duration: 0.2), value: store.notices.last?.id)
        .animation(reduceMotion ? nil : .easeOut(duration: 0.2), value: visibleSwitch?.id)
    }

    private var visibleSwitch: SwitchUndo? {
        store.lastSwitch.flatMap { $0.id == store.seenSwitch ? nil : $0 }
    }

    /// The newest notice, unless the user has flipped a switch after it.
    private var newestNotice: Notice? {
        store.notices.last.flatMap { notice in
            visibleSwitch.map { $0.date > notice.date } == true ? nil : notice
        }
    }

    private func accentColor(for kind: Notice.Kind) -> Color {
        switch kind {
        case .error: return StateGlyph.critical.color
        case .warning: return StateGlyph.problem.color
        case .success: return StateGlyph.fine.color
        case .info: return Theme.brand
        }
    }

    private func bar(
        glyph: StateGlyph?,
        accent: Color,
        text: String,
        detail: String?,
        @ViewBuilder buttons: () -> some View,
        close: @escaping () -> Void
    ) -> some View {
        let symbol = glyph.map { GlyphView(glyph: $0, size: 15).frame(width: 20) }
        let buttons = buttons(), closeButton = CloseButton(action: close)
        return VStack(spacing: 0) {
            Rectangle()
                .fill(accent.opacity(contrast == .increased ? 0.9 : 0.55))
                .frame(height: contrast == .increased ? 2 : 1.5)
            // Beside the inspector of a small window two buttons would leave no room for the words, so there they stand below.
            ViewThatFits(in: .horizontal) {
                HStack(alignment: .center, spacing: 10) {
                    symbol
                    words(text, detail, lines: 6)
                    Spacer(minLength: 12)
                    HStack(spacing: 8) { buttons }
                    closeButton
                }
                HStack(alignment: .top, spacing: 10) {
                    symbol.padding(.top, 2)
                    VStack(alignment: .leading, spacing: 8) {
                        words(text, detail, lines: 10)
                        HStack(spacing: 8) { buttons }
                    }
                    Spacer(minLength: 0)
                    closeButton
                }
            }
            .controlSize(.large)
            .padding(.horizontal, Theme.pageEdge)
            .padding(.vertical, 12)
        }
        .background {
            ZStack {
                Rectangle().fill(.bar)
                Rectangle().fill(accent.opacity(colorScheme == .dark ? 0.08 : 0.05))
            }
        }
        .accessibilityElement(children: .contain)
        .transition(.move(edge: .bottom).combined(with: .opacity))
    }

    private func words(_ text: String, _ detail: String?, lines: Int) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(text).font(.cardTitle)
            if let detail, !detail.isEmpty {
                if detail.count > 200 || detail.split(separator: "\n").count > 3 {
                    NoticeDetails(title: text, detail: detail)
                } else {
                    Text(detail).font(.body).foregroundStyle(.detail).textSelection(.enabled).lineLimit(lines).help(detail)
                }
            }
        }
        // The window asks for the least height too. Without a least width the text would answer with one letter in each
        // line, and the whole window would slide up. The ideal width is the least one beside the buttons.
        .frame(minWidth: 160, idealWidth: 180, alignment: .leading)
        .fixedSize(horizontal: false, vertical: true)
    }
}

/// Long lists of files should never push a small window out of the way.
/// Keep the reason visible and make the complete message selectable.
private struct NoticeDetails: View {
    let title: String
    let detail: String
    @State private var expanded = false

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(detail.split(separator: "\n").first.map(String.init) ?? detail)
                .font(.body).foregroundStyle(.detail).lineLimit(2)
            Button {
                expanded = true
            } label: {
                Label("Show full message", systemImage: "text.alignleft")
                    .font(.body.weight(.medium)).foregroundStyle(.brandInk)
                    .frame(minHeight: 28).contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .popover(isPresented: $expanded, arrowEdge: .top) {
                VStack(alignment: .leading, spacing: 12) {
                    Text(title).font(.sectionTitle).accessibilityAddTraits(.isHeader)
                    Divider()
                    ScrollView {
                        Text(detail).lineSpacing(4).textSelection(.enabled)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    .frame(maxHeight: 255)
                    HStack {
                        Button("Copy") { Clipboard.copy(title + "\n" + detail) }
                        Spacer()
                        Button("Done") { expanded = false }.keyboardShortcut(.defaultAction)
                    }
                }
                .padding(18).frame(width: 480)
            }
        }
    }
}

/// Takes a notice away, with a comfortable click target and hover ring.
struct CloseButton: View {
    let action: () -> Void
    @State private var isHovered = false
    @Environment(\.colorSchemeContrast) private var contrast

    var body: some View {
        Button(action: action) {
            Image(systemName: "xmark")
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(isHovered ? AnyShapeStyle(.primary) : AnyShapeStyle(.detail))
                .frame(width: 32, height: 32)
                .background {
                    Circle()
                        .fill(isHovered ? AnyShapeStyle(.cardHoverFill) : AnyShapeStyle(Color.clear))
                        .strokeBorder(
                            isHovered || contrast == .increased ? AnyShapeStyle(.cardBorder) : AnyShapeStyle(Color.clear),
                            lineWidth: contrast == .increased ? 1.25 : 1
                        )
                }
                .contentShape(Circle())
        }
        .buttonStyle(.plain)
        .onHover { isHovered = $0 }
        .accessibilityLabel("Close")
        .help("Close")
    }
}

extension Notice.Kind {
    var glyph: StateGlyph? {
        switch self {
        case .success: return .fine
        case .info: return nil
        case .warning: return .problem
        case .error: return .critical
        }
    }
}
