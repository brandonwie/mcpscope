import SwiftUI

extension View {
    /// Says at the bottom of the window what a change has done, and offers to take it back.
    func showsNotices(of store: AppStore) -> some View {
        safeAreaInset(edge: .bottom, spacing: 0) { NoticeBar(store: store) }
    }
}

/// One quiet bar. An error stays until the user closes it. Everything else leaves by itself.
private struct NoticeBar: View {
    let store: AppStore
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        VStack(spacing: 0) {
            // An error is never replaced by a success.
            if let notice = store.notices.last(where: { $0.kind == .error }) ?? newestNotice {
                bar(glyph: notice.kind.glyph, text: notice.text, detail: notice.detail) {
                    if notice.kind == .error || notice.namesRepair || notice.detail?.contains("\n") == true {
                        Button("Copy") { Clipboard.copy([notice.text, notice.detail].compactMap { $0 }.joined(separator: "\n")) }
                    }
                    if let id = notice.backupID {
                        Button("Undo…") { store.askToUndo(notice) }.disabled(store.isPending(.backup(id)))
                    }
                    if let repo = notice.review.flatMap(store.repo) {
                        Button("Review…") {
                            store.dismiss(notice)
                            store.review(repo)
                        }
                    }
                } close: { store.dismiss(notice) }
                .id(notice.id)
            } else if let undo = visibleSwitch {
                bar(glyph: nil, text: undo.text + ".", detail: nil) {
                    Button("Undo") { store.undoLastSwitch() }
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

    private func bar(glyph: StateGlyph?, text: String, detail: String?, @ViewBuilder buttons: () -> some View,
                     close: @escaping () -> Void) -> some View {
        let symbol = glyph.map { GlyphView(glyph: $0, size: 14).frame(width: 16) }
        let buttons = buttons(), closeButton = CloseButton(action: close)
        return VStack(spacing: 0) {
            Divider()
            // Beside the inspector of a small window two buttons would leave no room for the words, so there they stand below.
            ViewThatFits(in: .horizontal) {
                HStack(alignment: .firstTextBaseline, spacing: 10) {
                    symbol
                    words(text, detail, lines: 6)
                    Spacer(minLength: 12)
                    buttons
                    closeButton
                }
                HStack(alignment: .firstTextBaseline, spacing: 10) {
                    symbol
                    VStack(alignment: .leading, spacing: 8) {
                        words(text, detail, lines: 10)
                        HStack(spacing: 10) { buttons }
                    }
                    Spacer(minLength: 0)
                    closeButton
                }
            }
            .padding(.horizontal, Theme.pageEdge)
            .padding(.vertical, 10)
        }
        .background(.bar)
        .accessibilityElement(children: .contain)
        .transition(.move(edge: .bottom).combined(with: .opacity))
    }

    private func words(_ text: String, _ detail: String?, lines: Int) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(text)
            if let detail, !detail.isEmpty {
                Text(detail).font(.detail).foregroundStyle(.detail).textSelection(.enabled).lineLimit(lines).help(detail)
            }
        }
        // The window asks for the least height too. Without a least width the text would answer with one letter in each
        // line, and the whole window would slide up. The ideal width is the least one beside the buttons.
        .frame(minWidth: 160, idealWidth: 180, alignment: .leading)
        .fixedSize(horizontal: false, vertical: true)
    }
}

/// Takes a notice away.
struct CloseButton: View {
    let action: () -> Void

    var body: some View {
        Button("Close", systemImage: "xmark", action: action).labelStyle(.iconOnly).buttonStyle(.borderless).help("Close")
    }
}

extension Notice.Kind {
    var glyph: StateGlyph? {
        switch self {
        case .success: return .fine
        case .info: return nil
        case .warning, .error: return .problem
        }
    }
}
