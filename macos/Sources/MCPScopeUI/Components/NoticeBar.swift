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
                    if notice.kind == .error || notice.namesRepair {
                        Button("Copy") { Clipboard.copy([notice.text, notice.detail].compactMap { $0 }.joined(separator: "\n")) }
                    }
                    if notice.backupID != nil { Button("Undo…") { store.askToUndo(notice) } }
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
                    try? await Task.sleep(for: .seconds(8))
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
        VStack(spacing: 0) {
            Divider()
            HStack(alignment: .firstTextBaseline, spacing: 10) {
                if let glyph { GlyphView(glyph: glyph, size: 14).frame(width: 16) }
                VStack(alignment: .leading, spacing: 2) {
                    Text(text)
                    if let detail, !detail.isEmpty {
                        Text(detail).font(.detail).foregroundStyle(.detail).textSelection(.enabled).lineLimit(6)
                    }
                }
                // The window asks for the least height too. Without a least width the text would answer with one
                // letter in each line, and the whole window would slide up. Beside an inspector there is not much more.
                .frame(minWidth: 160, alignment: .leading)
                .fixedSize(horizontal: false, vertical: true)
                Spacer(minLength: 12)
                buttons()
                CloseButton(action: close)
            }
            .padding(.horizontal, Theme.pageEdge)
            .padding(.vertical, 10)
        }
        .background(.bar)
        .accessibilityElement(children: .contain)
        .transition(.move(edge: .bottom).combined(with: .opacity))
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
